package maint

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/inverse-inc/go-utils/log"
	"github.com/inverse-inc/go-utils/sharedutils"
	"github.com/robfig/cron/v3"
	"github.com/segmentio/kafka-go"
	"github.com/segmentio/kafka-go/sasl/plain"
)

var ChanPfFlow chan []*PfFlows = make(chan []*PfFlows, 1000)

type PfFlowJob struct {
	Task
	ReadTopic       string
	Brokers         []string
	GroupID         string
	UUID            string
	UserName        string
	Password        string
	FilterEvents    int
	fingerprintChan chan []*PfFlows
	readerClientID  string
	// drainOnStop makes run process the flows it handed over (the shared
	// flow pipeline, see DrainFlowPipeline) before closing its reader on
	// shutdown. Only Run sets it: the pipeline cannot be used afterwards.
	drainOnStop bool
	// ReadKafka: read the flows of ReadTopic (written by the Fingerbank
	// collector, or by pfflow_receiver in a cluster). Off, only the
	// pfflow_receiver of this server feeds the pipeline (output direct).
	ReadKafka      bool
	stopLocalFlows func()
}

// acceptLocalFlows lets the pfflow_receiver of this process hand flows over
// (output direct) until the returned function is called, before the pipeline
// is drained.
func (j *PfFlowJob) acceptLocalFlows(ctx context.Context) func() {
	setLocalFlowSink(func(p *PfFlows) bool {
		return j.deliverFlows(ctx, p)
	})

	var once sync.Once
	return func() {
		once.Do(func() { setLocalFlowSink(nil) })
	}
}

var hostname, _ = os.Hostname()

func defaultFromConfig[T any](config map[string]interface{}, name string, defaultVal T) T {
	i := config[name]
	if i == nil {
		return defaultVal
	}

	if v, ok := i.(T); ok {
		return v
	}

	return defaultVal
}

func defaultIntConfig(config map[string]interface{}, name string, defaultVal int) int {
	i := config[name]
	if i == nil {
		return defaultVal
	}

	switch v := i.(type) {
	case string:
		val, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return defaultVal
		}

		return int(val)
	case int64:
		return int(v)
	case float64:
		return int(v)
	default:
		return defaultVal
	}
}

func NewPfFlowJob(config map[string]interface{}) JobSetupConfig {
	var hosts []string
	if brokers, ok := config["kafka_brokers"].([]interface{}); ok {
		hosts = interfaceArrayToStringArray(brokers)
	}
	SetupKafka(config)

	fingerbankChan := SetupFingerPrintingJob(config)
	return &PfFlowJob{
		Task:            SetupTask(config),
		Brokers:         hosts,
		GroupID:         defaultFromConfig(config, "group_id", ""),
		ReadTopic:       defaultFromConfig(config, "read_topic", ""),
		UUID:            defaultFromConfig(config, "uuid", ""),
		UserName:        defaultFromConfig(config, "kafka_user", ""),
		Password:        defaultFromConfig(config, "kafka_pass", ""),
		fingerprintChan: fingerbankChan,
		ReadKafka:       enabledSetting(config, "read_kafka", true),
	}
}

// enabledSetting returns an enabled/disabled setting, defaultVal when missing.
func enabledSetting(config map[string]interface{}, name string, defaultVal bool) bool {
	v, ok := config[name].(string)
	if !ok || v == "" {
		return defaultVal
	}

	return sharedutils.ISENABLED[v]
}

// startSchedule starts a job that runs until pfcron stops: at once, then
// every startRetryInterval until the job reports it started (markStarted), and
// never again after that. wrapJob keeps a fire from running while the
// previous one still runs. A fire can be skipped without the job running
// (wrapJob: not the processing node, or a previous fire still running); with
// a schedule that only fired once the job would then never run. robfig/cron
// stops asking a schedule once it returned the zero time, so the job must not
// stop before pfcron does (see PfFlowJob.Run).
type startSchedule struct {
	first   atomic.Bool
	started atomic.Bool
}

const startRetryInterval = time.Minute

func (s *startSchedule) Next(n time.Time) time.Time {
	if s.started.Load() {
		return time.Time{}
	}

	if s.first.CompareAndSwap(false, true) {
		return n
	}

	return n.Add(startRetryInterval)
}

// markStarted stops the retries: the job runs and only returns when pfcron
// stops.
func (s *startSchedule) markStarted() {
	s.started.Store(true)
}

// pfflowSchedule is shared by every PfFlowJob: wrapJob builds a new one on
// every fire, cron keeps the one GetConfiguredJobs built.
var pfflowSchedule startSchedule

func (j *PfFlowJob) Schedule() cron.Schedule {
	return &pfflowSchedule
}

func (j *PfFlowJob) kafkaDialer() *kafka.Dialer {
	dialer := kafka.Dialer{
		DualStack: true,
		Timeout:   10 * time.Second,
	}

	if j.UserName != "" && j.Password != "" {
		dialer.SASLMechanism = plain.Mechanism{
			Username: j.UserName,
			Password: j.Password,
		}
	}

	return &dialer
}

// kafkaClient returns a low level client used for consumer group offset
// inspection and repair.
func (j *PfFlowJob) kafkaClient() *kafka.Client {
	transport := &kafka.Transport{
		Dial: (&net.Dialer{
			Timeout:   10 * time.Second,
			DualStack: true,
		}).DialContext,
	}

	if j.UserName != "" && j.Password != "" {
		transport.SASL = plain.Mechanism{
			Username: j.UserName,
			Password: j.Password,
		}
	}

	return &kafka.Client{
		Addr:      kafka.TCP(j.Brokers...),
		Timeout:   10 * time.Second,
		Transport: transport,
	}
}

// readTimeout bounds one FetchMessage call. When it expires without a message
// the consumer group offset is checked against the partition log end.
const readTimeout = 60 * time.Second

// readerSeq makes the client ID of every reader unique, see newReader.
var readerSeq atomic.Uint64

// newReader creates a consumer group reader with a client ID of its own,
// recorded in readerClientID, so the group member it joins as can be told
// apart from other members (see noPartitionAssigned), including one left by
// an earlier reader of the same process.
func (j *PfFlowJob) newReader(ctx context.Context, dialer *kafka.Dialer) *kafka.Reader {
	d := *dialer
	d.ClientID = fmt.Sprintf("pfflow-%s-%d-%d", hostname, os.Getpid(), readerSeq.Add(1))
	j.readerClientID = d.ClientID
	return kafka.NewReader(kafka.ReaderConfig{
		Brokers:  j.Brokers,
		Topic:    j.ReadTopic,
		GroupID:  j.GroupID,
		MaxBytes: 10e6, // 10MB
		Dialer:   &d,
		// Commit offsets asynchronously once a second. With the default (0)
		// kafka-go commits synchronously on every CommitMessages, which costs
		// one broker round trip per flow and caps the consumer well below the
		// flow rate of a large deployment.
		CommitInterval: time.Second,
		Logger: kafka.LoggerFunc(func(msg string, args ...interface{}) {
			log.LogDebugf(ctx, "kafka reader: "+msg, args...)
		}),
		// Without an ErrorLogger kafka-go silently retries forever when the
		// group offset is past the end of the partition.
		ErrorLogger: kafka.LoggerFunc(func(msg string, args ...interface{}) {
			log.LogErrorf(ctx, "kafka reader: "+msg, args...)
		}),
		// Return OffsetOutOfRange from FetchMessage instead of retrying the
		// fetch forever, so Run() can repair a stranded group offset as soon
		// as the broker reports it rather than after readTimeout of silence.
		OffsetOutOfRangeError: true,
	})
}

// strandedCheckInterval bounds how long a stranded partition can go unnoticed
// while other partitions of the topic keep delivering messages (the idle-read
// path only fires when the whole topic is silent).
const strandedCheckInterval = 5 * time.Minute

// repairCooldown is how long Run() waits before retrying a failed offset
// reset, so a reset that cannot succeed (see commitGroupOffsets) does not
// close and rebuild the reader every readTimeout.
const repairCooldown = 5 * time.Minute

// isStrandedOffset reports whether a committed group offset lies past the end
// of its partition, which happens when the topic was deleted and recreated
// behind the consumer: kafka-go then fetches from an offset that does not
// exist and never advances. committed < 0 means the group has no offset for
// the partition and lastOffset < 0 that the log end is unknown; neither is
// stranded.
//
// lastOffset == 0 is ambiguous. kafka-go pre-seeds LastOffset to 0 for every
// partition it asks about and only overwrites it from the broker's answer, so
// a partition missing from the ListOffsets response looks exactly like a
// recreated partition nobody has produced to yet. Rewinding a healthy group on
// the former would replay the whole topic, so 0 is only trusted when
// brokerConfirmed is set: the broker itself just answered OffsetOutOfRange for
// the group's offset, which proves the offset does not exist on the partition.
func isStrandedOffset(committed, lastOffset int64, brokerConfirmed bool) bool {
	if lastOffset < 0 || committed <= lastOffset {
		return false
	}

	return lastOffset > 0 || brokerConfirmed
}

// metadataTimeout bounds one metadata request in WaitForTopic, so a broker
// that accepted the connection but stopped answering is redialled.
const metadataTimeout = 10 * time.Second

// topicNotReady reports whether a metadata error only means that the topic
// does not exist yet (or is being created), as opposed to a broker problem.
func topicNotReady(err error) bool {
	return errors.Is(err, kafka.UnknownTopicOrPartition) || errors.Is(err, kafka.LeaderNotAvailable)
}

// WaitForTopic polls the broker every second until the topic appears or the
// context is done. Only the topic's own metadata is requested, so an error on
// another topic of the cluster cannot hold pfflow back; kafka-go sends that
// request with auto-creation allowed, so a broker that auto-creates topics
// creates it at the first poll. onMissing, if not nil, is called the first time
// the topic is found missing. Any other metadata error is returned instead of
// retried on the same connection: the caller redials with a backoff, which
// also covers a broker that restarted under this connection.
func WaitForTopic(dialer *kafka.Dialer, ctx context.Context, brokerAddr string, topic string, onMissing func()) error {
	conn, err := dialer.DialContext(ctx, "tcp", brokerAddr)
	if err != nil {
		return fmt.Errorf("failed to dial broker: %w", err)
	}
	defer conn.Close()

	// Expire the connection when ctx is done (shutdown) so a pending request
	// returns at once instead of at its deadline.
	// The mutex keeps a per-request deadline set below from overriding it.
	var deadlineMu sync.Mutex
	stop := context.AfterFunc(ctx, func() {
		deadlineMu.Lock()
		defer deadlineMu.Unlock()
		conn.SetDeadline(time.Now())
	})
	defer stop()

	// Check at once, then every second.
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		// ReadPartitions has no deadline of its own: a broker that accepted
		// the connection but stopped answering would block it forever.
		deadlineMu.Lock()
		if ctx.Err() == nil {
			conn.SetDeadline(time.Now().Add(metadataTimeout))
		}
		deadlineMu.Unlock()

		partitions, err := conn.ReadPartitions(topic)
		if ctx.Err() != nil {
			return fmt.Errorf("waiting for topic creation: %w", ctx.Err())
		}

		if err == nil && len(partitions) > 0 {
			return nil
		}

		if err != nil && !topicNotReady(err) {
			return fmt.Errorf("failed to read partitions: %w", err)
		}

		if onMissing != nil {
			onMissing()
			onMissing = nil
		}

		select {
		case <-ctx.Done():
			return fmt.Errorf("waiting for topic creation: %w", ctx.Err())
		case <-ticker.C:
		}
	}
}

// maxTopicWaitDelay caps the backoff between two waitForTopic attempts.
const maxTopicWaitDelay = 30 * time.Second

// waitForTopic blocks until a broker answers and the read topic exists. The
// reader must not join the consumer group before that: kafka-go assigns no
// partition for a topic that does not exist yet (UnknownTopicOrPartition is
// treated as an empty assignment), and with pfflow as the only member of the
// group no rebalance ever follows, so the reader would stay idle forever.
// WaitForTopic returns at once when the broker cannot be dialled (pfcron
// usually starts before Kafka) or fails, so it is retried here with a backoff,
// cycling through the brokers. While a broker answers and the topic is only
// missing, WaitForTopic keeps polling it without backing off. It returns false
// if ctx is done first.
func (j *PfFlowJob) waitForTopic(ctx context.Context, dialer *kafka.Dialer) bool {
	delay := time.Second
	waited := false
	onMissing := func() {
		if !waited {
			log.LogInfof(ctx, "waiting for Kafka topic %s to be created", j.ReadTopic)
			waited = true
		}
	}

	if len(j.Brokers) == 0 {
		log.LogErrorf(ctx, "pfflow: no Kafka broker configured (kafka_brokers is empty)")
		return false
	}

	for attempt := 0; ; attempt++ {
		broker := j.Brokers[attempt%len(j.Brokers)]
		err := WaitForTopic(dialer, ctx, broker, j.ReadTopic, onMissing)
		if err == nil {
			if attempt > 0 || waited {
				log.LogInfof(ctx, "Kafka topic %s is available", j.ReadTopic)
			}

			return true
		}

		if ctx.Err() != nil {
			return false
		}

		log.LogInfof(ctx, "waiting for Kafka topic %s on %s: %s, retrying in %v", j.ReadTopic, broker, err.Error(), delay)
		if !sleepCtx(ctx, delay) {
			return false
		}

		delay = min(delay*2, maxTopicWaitDelay)
	}
}

// sleepCtx sleeps for d or until ctx is done, and reports whether it slept
// for the whole of d.
func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// idleAssignmentChecks is the number of consecutive idle reads (readTimeout
// each) after which the consumer group assignment is checked.
const idleAssignmentChecks = 2

// noPartitionAssigned reports whether the member with clientID is in the
// stable consumer group while no member owns a partition of topic. A reader
// that joined the group while the topic did not exist ends up there and
// kafka-go never recovers on its own (see waitForTopic). Members of other
// topics sharing the group_id, or another pfflow owning the partitions, do
// not make the reader stuck; neither does a group the reader has not joined
// (yet) or one that is rebalancing: recreating the reader would only force
// rebalances on the other members.
func noPartitionAssigned(group kafka.DescribeGroupsResponseGroup, topic, clientID string) bool {
	if group.GroupState != "Stable" {
		return false
	}

	joined := false
	for _, m := range group.Members {
		if m.ClientID == clientID {
			joined = true
		}

		for _, t := range m.MemberAssignments.Topics {
			if t.Topic == topic && len(t.Partitions) > 0 {
				return false
			}
		}
	}

	return joined
}

// groupHasNoAssignment asks the group coordinator whether the current reader
// is stuck without any partition of the read topic (see noPartitionAssigned).
func (j *PfFlowJob) groupHasNoAssignment(ctx context.Context, client *kafka.Client) (bool, error) {
	resp, err := client.DescribeGroups(ctx, &kafka.DescribeGroupsRequest{GroupIDs: []string{j.GroupID}})
	if err != nil {
		return false, err
	}

	for _, g := range resp.Groups {
		if g.GroupID != j.GroupID {
			continue
		}

		if g.Error != nil {
			return false, g.Error
		}

		return noPartitionAssigned(g, j.ReadTopic, j.readerClientID), nil
	}

	return false, nil
}

// staleGroupOffsets returns, for every partition of the read topic whose
// committed group offset is past the partition's last offset, the commit that
// moves it back to the partition's first offset (everything on a recreated
// topic is still unread, so nothing is skipped; see isStrandedOffset for how
// a stranded offset is recognised and what brokerConfirmed allows). This
// happens when the topic is deleted and recreated behind the consumer: the
// group keeps its old (now unreachable) offset and kafka-go waits forever for
// the log to catch up with it.
func (j *PfFlowJob) staleGroupOffsets(ctx context.Context, client *kafka.Client, brokerConfirmed bool) ([]kafka.OffsetCommit, error) {
	meta, err := client.Metadata(ctx, &kafka.MetadataRequest{Topics: []string{j.ReadTopic}})
	if err != nil {
		return nil, err
	}

	partitions := []int{}
	for _, t := range meta.Topics {
		if t.Name != j.ReadTopic {
			continue
		}

		if t.Error != nil {
			return nil, t.Error
		}

		for _, p := range t.Partitions {
			partitions = append(partitions, p.ID)
		}
	}

	if len(partitions) == 0 {
		return nil, nil
	}

	// Committed offsets first, log ends second. Both only grow, so a commit
	// by another group member landing between the two calls can only make
	// the log end larger than what was committed, never the reverse; the
	// opposite order produced false "reset behind the consumer" alarms.
	fetched, err := client.OffsetFetch(ctx, &kafka.OffsetFetchRequest{
		GroupID: j.GroupID,
		Topics:  map[string][]int{j.ReadTopic: partitions},
	})
	if err != nil {
		return nil, err
	}

	if fetched.Error != nil {
		return nil, fetched.Error
	}

	offsetRequests := make([]kafka.OffsetRequest, 0, 2*len(partitions))
	for _, p := range partitions {
		offsetRequests = append(offsetRequests, kafka.FirstOffsetOf(p), kafka.LastOffsetOf(p))
	}

	listed, err := client.ListOffsets(ctx, &kafka.ListOffsetsRequest{
		Topics: map[string][]kafka.OffsetRequest{j.ReadTopic: offsetRequests},
	})
	if err != nil {
		return nil, err
	}

	logOffsets := map[int]kafka.PartitionOffsets{}
	for _, po := range listed.Topics[j.ReadTopic] {
		if po.Error != nil {
			return nil, po.Error
		}

		logOffsets[po.Partition] = po
	}

	stale := []kafka.OffsetCommit{}
	for _, p := range fetched.Topics[j.ReadTopic] {
		if p.Error != nil {
			return nil, p.Error
		}

		lo, ok := logOffsets[p.Partition]
		if !ok || !isStrandedOffset(p.CommittedOffset, lo.LastOffset, brokerConfirmed) {
			continue
		}

		// Everything on the recreated partition is still unread: restart from
		// its first offset rather than skipping to the end.
		target := max(lo.FirstOffset, 0)
		log.LogErrorf(
			ctx,
			"consumer group %s offset %d on %s/%d is past the log end offset %d (topic recreated behind the consumer), resetting to %d",
			j.GroupID, p.CommittedOffset, j.ReadTopic, p.Partition, lo.LastOffset, target,
		)
		stale = append(stale, kafka.OffsetCommit{Partition: p.Partition, Offset: target})
	}

	return stale, nil
}

// commitGroupOffsets commits offsets for the group outside of any generation
// (GenerationID -1, the admin / simple-consumer path). The broker only accepts
// that while the consumer group is Empty, so this process's reader must have
// been closed (and have left the group) first; the retries cover the leave
// propagating. It cannot succeed while another member is in the group, e.g. a
// second pfcron instance consuming the same topic: the caller then backs off
// for repairCooldown instead of rebuilding the reader every readTimeout.
func (j *PfFlowJob) commitGroupOffsets(ctx context.Context, client *kafka.Client, commits []kafka.OffsetCommit) error {
	var err error
	for attempt := 0; attempt < 5; attempt++ {
		if attempt > 0 {
			if !sleepCtx(ctx, 2*time.Second) {
				return ctx.Err()
			}
		}

		var resp *kafka.OffsetCommitResponse
		resp, err = client.OffsetCommit(ctx, &kafka.OffsetCommitRequest{
			GroupID:      j.GroupID,
			GenerationID: -1,
			Topics:       map[string][]kafka.OffsetCommit{j.ReadTopic: commits},
		})
		if err == nil {
			for _, p := range resp.Topics[j.ReadTopic] {
				if p.Error != nil {
					err = p.Error
					break
				}
			}
		}

		if err == nil {
			return nil
		}

		log.LogWarnf(ctx, "resetting consumer group %s offsets (attempt %d): %s", j.GroupID, attempt+1, err.Error())
	}

	return err
}

// restartDelay is how long Run waits before running pfflow again after it
// stopped on its own.
const restartDelay = 30 * time.Second

// Run consumes the read topic until pfcron stops (see Shutdown). Its schedule
// does not fire again once it started (see startSchedule), so it restarts
// pfflow itself if it stops before that, on a panic for example.
func (j *PfFlowJob) Run() {
	ctx := log.LoggerNewContext(shutdownCtx)
	pfflowSchedule.markStarted()
	j.stopLocalFlows = j.acceptLocalFlows(ctx)
	if !j.ReadKafka || len(j.Brokers) == 0 {
		if j.ReadKafka {
			log.LogErrorf(ctx, "pfflow: no Kafka broker configured (kafka_brokers is empty), not consuming; only the flows of the local pfflow_receiver (output direct) are processed")
		}

		// only the pfflow_receiver of this server feeds the pipeline
		<-shutdownCtx.Done()
		j.stopLocalFlows()
		DrainFlowPipeline(ctx, pipelineDrainTimeout)
		log.LogInfof(ctx, "pfflow stopped")
		return
	}

	j.drainOnStop = true
	for {
		func() {
			defer func() {
				if r := recover(); r != nil {
					log.LogErrorf(ctx, "pfflow panic: %v", r)
				}
			}()

			j.run(shutdownCtx)
		}()

		if shutdownCtx.Err() != nil {
			return
		}

		log.LogErrorf(ctx, "pfflow stopped unexpectedly, restarting it in %s", restartDelay)
		if !sleepCtx(shutdownCtx, restartDelay) {
			return
		}
	}
}

// commitTimeout bounds queueing one offset commit (see run).
const commitTimeout = 10 * time.Second

// run consumes the read topic until ctx is done. When ctx is done, the flows
// already handed over are processed first (DrainFlowPipeline), then the reader
// is closed, which commits the pending offsets and leaves the consumer group,
// so the next consumer resumes after flows that were processed and gets the
// partitions without waiting for the session of this one to time out.
func (j *PfFlowJob) run(ctx context.Context) {
	// A context carrying a logger: with a bare context every Log*f call (and
	// the kafka-go Logger/ErrorLogger closures, invoked on every 1s commit)
	// rebuilds a logger, syslog dial included, before filtering the line.
	ctx = log.LoggerNewContext(ctx)
	var r *kafka.Reader
	maxReconnectDelay := 60 * time.Second
	reconnectDelay := 1 * time.Second
	consecutiveErrors := 0

	closeReader := func() {
		if r == nil {
			return
		}

		if err := r.Close(); err != nil {
			log.LogErrorf(ctx, "failed to close kafka reader: %v", err)
		}

		r = nil
	}

	defer func() {
		// Offsets of handed over flows are committed every second while they
		// may still wait in the pipeline, and Close() commits the last ones:
		// process them before pfcron exits.
		if j.drainOnStop && ctx.Err() != nil {
			if j.stopLocalFlows != nil {
				j.stopLocalFlows()
			}
			DrainFlowPipeline(ctx, pipelineDrainTimeout)
		}

		closeReader()
		log.LogInfof(ctx, "pfflow stopped")
	}()

	dialer := j.kafkaDialer()
	client := j.kafkaClient()
	idleReads := 0
	// lastCheckErr is the last error of the assignment check, logged once
	// rather than at every check: a group shared with a consumer kafka-go's
	// DescribeGroups cannot decode (e.g. a Kafka 3.x Java client) fails it
	// for as long as that consumer runs, while consuming keeps working.
	lastCheckErr := ""

	nextStrandedCheck := time.Now().Add(strandedCheckInterval)
	var repairBlockedUntil time.Time

	// reconnectBackoff sleeps before the reader is rebuilt, doubling the delay
	// up to maxReconnectDelay while errors keep coming; a successful read
	// resets it.
	reconnectBackoff := func() {
		consecutiveErrors++
		if reconnectDelay < maxReconnectDelay {
			reconnectDelay = min(reconnectDelay*2, maxReconnectDelay)
		}

		log.LogWarnf(ctx, "Reconnecting to Kafka in %v...", reconnectDelay)
		sleepCtx(ctx, reconnectDelay)
	}

	// repairStrandedOffsets looks for group offsets past their partition's log
	// end and resets them. brokerConfirmed says the broker itself just
	// reported the group's offset as out of range (see isStrandedOffset). It
	// returns true only when offsets were actually reset; the reader is closed
	// whenever a reset was attempted, whether or not it succeeded.
	repairStrandedOffsets := func(reason string, brokerConfirmed bool) bool {
		nextStrandedCheck = time.Now().Add(strandedCheckInterval)
		if time.Now().Before(repairBlockedUntil) {
			log.LogDebugf(ctx, "consumer group %s offset repair (%s) skipped, previous attempt failed, retrying after %s", j.GroupID, reason, repairBlockedUntil.Format(time.RFC3339))
			return false
		}

		stale, err := j.staleGroupOffsets(ctx, client, brokerConfirmed)
		if err != nil {
			log.LogWarnf(ctx, "unable to check consumer group %s offsets (%s): %s", j.GroupID, reason, err.Error())
			return false
		}

		if len(stale) == 0 {
			return false
		}

		closeReader()
		if err := j.commitGroupOffsets(ctx, client, stale); err != nil {
			repairBlockedUntil = time.Now().Add(repairCooldown)
			log.LogErrorf(ctx, "failed to reset consumer group %s offsets: %s (the reset is only accepted while the group is empty; another consumer of %s in the same group, e.g. a second pfcron instance, prevents it; next attempt after %s)", j.GroupID, err.Error(), j.ReadTopic, repairBlockedUntil.Format(time.RFC3339))
			return false
		}

		log.LogInfof(ctx, "consumer group %s offsets reset on %d partition(s) of %s", j.GroupID, len(stale), j.ReadTopic)
		return true
	}

	for ctx.Err() == nil {
		// Create or recreate the reader
		if r == nil {
			if !j.waitForTopic(ctx, dialer) {
				return
			}

			log.LogInfof(ctx, "Connecting to Kafka brokers: %v, topic: %s, group: %s", j.Brokers, j.ReadTopic, j.GroupID)
			r = j.newReader(ctx, dialer)
			idleReads = 0
		}

		// Use a timeout context to avoid blocking forever if Kafka is unresponsive
		readCtx, cancel := context.WithTimeout(ctx, readTimeout)
		m, err := r.FetchMessage(readCtx)
		cancel()
		if err != nil {
			// Shutting down: the read was cancelled, not a Kafka error.
			if ctx.Err() != nil {
				return
			}

			// Check if it's just a timeout (no messages available) vs a real error.
			// FetchMessage returns ctx.Err() as is (only ReadMessage wraps it in
			// "fetching message: %w"); errors.Is matches either way.
			if errors.Is(err, context.DeadlineExceeded) {
				// No message for a whole readTimeout: either the topic is idle
				// or the group offset is stranded past the end of a recreated
				// topic, which kafka-go never recovers from on its own.
				if repairStrandedOffsets("idle topic", false) {
					continue
				}

				log.LogDebugf(ctx, "no message on %s for %s", j.ReadTopic, readTimeout)

				// An idle read is also what a reader without any assigned
				// partition looks like: check the group assignment.
				idleReads++
				if r != nil && idleReads%idleAssignmentChecks == 0 {
					stuck, err := j.groupHasNoAssignment(ctx, client)
					if err != nil {
						if err.Error() != lastCheckErr {
							log.LogWarnf(ctx, "unable to check consumer group %s assignment: %s (logged once until it changes; a stuck reader cannot be detected meanwhile)", j.GroupID, err.Error())
						} else {
							log.LogDebugf(ctx, "unable to check consumer group %s assignment: %s", j.GroupID, err.Error())
						}

						lastCheckErr = err.Error()
						continue
					}

					if lastCheckErr != "" {
						log.LogInfof(ctx, "consumer group %s assignment check works again", j.GroupID)
						lastCheckErr = ""
					}

					if stuck {
						log.LogErrorf(ctx, "consumer group %s has no partition of %s assigned, recreating the reader", j.GroupID, j.ReadTopic)
						closeReader()
					}
				}

				continue
			}

			if errors.Is(err, kafka.OffsetOutOfRange) {
				// The broker told us directly that our offset does not exist
				// (OffsetOutOfRangeError in the reader config): repair now
				// instead of waiting for readTimeout of silence.
				log.LogErrorf(ctx, "consumer group %s offset out of range on %s: %s", j.GroupID, j.ReadTopic, err.Error())
				closeReader()
				if !repairStrandedOffsets("offset out of range", true) {
					// Nothing was reset (cooldown after a failed commit, the
					// offset check itself failed, or nothing looked stranded):
					// a new reader would get the same answer straight away, so
					// back off like any other read error instead of rebuilding
					// the reader in a tight loop.
					reconnectBackoff()
				}

				continue
			}

			log.LogErrorf(ctx, "Error reading from Kafka (attempt %d): %s", consecutiveErrors+1, err.Error())

			// Close the current reader on error
			closeReader()
			reconnectBackoff()
			continue
		}

		idleReads = 0

		// Reset error counter and delay on successful read
		if consecutiveErrors > 0 {
			log.LogInfof(ctx, "Successfully reconnected to Kafka after %d errors", consecutiveErrors)
			consecutiveErrors = 0
			reconnectDelay = 1 * time.Second
		}

		// Hand the flows over before committing the message: one fetched but
		// not handed over when pfcron stops is fetched again by the next
		// consumer instead of being committed by Close(). One handed over is
		// processed before Close() (see the deferred DrainFlowPipeline).
		if !j.deliver(ctx, m) {
			return
		}

		// Not ctx: on shutdown kafka-go could pick ctx.Done() over queueing
		// the commit and drop it, and the next consumer would read the flow
		// again. The commit is only queued (CommitInterval), Close() sends
		// it. Queueing blocks while kafka-go's commit queue is full (during a
		// rebalance, for example), hence the timeout: nothing else could
		// unblock it and pfcron would not stop.
		cctx, cancelCommit := context.WithTimeout(context.WithoutCancel(ctx), commitTimeout)
		err = r.CommitMessages(cctx, m)
		cancelCommit()
		if err != nil {
			log.LogWarnf(ctx, "unable to commit %s/%d offset %d: %s", m.Topic, m.Partition, m.Offset, err.Error())
		}

		// A partition can be stranded while the others keep delivering, in
		// which case the idle-read path above never fires; check periodically.
		// If a reset closes the reader, the next iteration recreates it.
		if time.Now().After(nextStrandedCheck) {
			repairStrandedOffsets("periodic check", false)
		}
	}
}

// deliver hands the flows of m to the aggregator and to the fingerprinting,
// and reports false if ctx was done first. Both channels are buffered but can
// fill up when their consumer falls behind; shutdown does not wait for room
// in them (flows already in them are processed, see run).
func (j *PfFlowJob) deliver(ctx context.Context, m kafka.Message) bool {
	pfFlows := &PfFlows{}
	if err := json.Unmarshal(m.Value, pfFlows); err != nil {
		log.LogErrorf(ctx, "Error unmarshaling message: %v", err)
		return true
	}

	return j.deliverFlows(ctx, pfFlows)
}

// deliverFlows hands flows (read from Kafka or received by pfflow's own
// listener) to the aggregator and to the fingerprinting.
func (j *PfFlowJob) deliverFlows(ctx context.Context, pfFlows *PfFlows) bool {
	select {
	case ChanPfFlow <- []*PfFlows{pfFlows}:
	case <-ctx.Done():
		return false
	}

	if j.fingerprintChan != nil {
		select {
		case j.fingerprintChan <- []*PfFlows{pfFlows}:
		case <-ctx.Done():
			return false
		}
	}

	return true
}

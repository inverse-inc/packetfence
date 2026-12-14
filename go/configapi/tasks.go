package configapi

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/inverse-inc/packetfence/go/pfconfigdriver"
	"github.com/inverse-inc/packetfence/go/redisclient"
	"github.com/redis/go-redis/v9"
)

// TaskStatus records the status of an async API task, read by
// /api/v1/pfqueue/task/<task_id>/status
type TaskStatus interface {
	Start(ctx context.Context, taskID string) error
	Completed(ctx context.Context, taskID string, result any) error
	Failed(ctx context.Context, taskID string, err any) error
}

// newTaskID is pf::UnifiedApi::Controller::task_id
func newTaskID() string {
	return "ApiTask:" + uuid.NewString()
}

const taskStatusTTL = 15 * time.Minute

// RedisTaskStatus writes the task status as pf::pfqueue::status_updater::redis
// does, in the pfqueue consumer redis. The client is created on first use.
type RedisTaskStatus struct {
	once   sync.Once
	client *redis.Client
	err    error
}

var defaultTaskStatus = &RedisTaskStatus{}

func (s *RedisTaskStatus) redis(ctx context.Context) (*redis.Client, error) {
	s.once.Do(func() {
		cfg := &redisclient.PfqueueConsumerConfig{}
		if s.err = pfconfigdriver.FetchDecodeSocket(ctx, cfg); s.err != nil {
			return
		}

		network := "tcp"
		if server := cfg.RedisArgs.Server; server != "" && server[0] == '/' {
			network = "unix"
		}

		s.client = redis.NewClient(&redis.Options{Addr: cfg.RedisArgs.Server, Network: network})
	})

	return s.client, s.err
}

// set is set_in_status_hash
func (s *RedisTaskStatus) set(ctx context.Context, taskID string, values ...any) error {
	client, err := s.redis(ctx)
	if err != nil {
		return err
	}

	key := taskID + "-Status"
	publishKey := key + "-Updates"
	_, err = client.TxPipelined(ctx, func(p redis.Pipeliner) error {
		p.HSet(ctx, key, values...)
		p.Expire(ctx, key, taskStatusTTL)
		p.Del(ctx, publishKey)
		p.RPush(ctx, publishKey, 1)
		return nil
	})

	return err
}

func (s *RedisTaskStatus) Start(ctx context.Context, taskID string) error {
	return s.set(ctx, taskID, "progress", 0, "status", 202, "message", "In Progress")
}

func (s *RedisTaskStatus) saveResults(ctx context.Context, taskID, key string, result any, status int, message string) error {
	encoded, err := json.Marshal(result)
	if err != nil {
		return err
	}

	return s.set(ctx, taskID, key, string(encoded), "status", status, "progress", 100, "message", message)
}

func (s *RedisTaskStatus) Completed(ctx context.Context, taskID string, result any) error {
	return s.saveResults(ctx, taskID, "item", result, 200, "Completed")
}

func (s *RedisTaskStatus) Failed(ctx context.Context, taskID string, err any) error {
	return s.saveResults(ctx, taskID, "error", err, 400, "Failed")
}

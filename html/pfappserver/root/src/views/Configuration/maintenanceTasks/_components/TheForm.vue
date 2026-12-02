<template>
  <base-form
    :form="form"
    :meta="meta"
    :schema="schema"
    :isLoading="isLoading"
  >
    <form-group-status namespace="status"
                       :column-label="$i18n.t('Status')"
                       :text="$i18n.t('Whether or not this task is enabled.\nRequires a restart of pfcron to be effective.')"
                       enabled-value="enabled"
                       disabled-value="disabled"
    />

    <form-group-identifier namespace="id"
                           :column-label="$i18n.t('Maintenance Task Name')"
                           disabled
    />

    <form-group-description namespace="description"
                            :column-label="$i18n.t('Description')"
                            disabled
    />

    <form-group-schedule v-show="wants('schedule')"
                         namespace="schedule"
                         :column-label="$i18n.t('Schedule')"
                         :options="schedulesOptions"
                         taggable
    />

    <form-group-batch v-show="wants('batch')"
                      namespace="batch"
                      :column-label="$i18n.t('Batch')"
                      :text="$i18n.t('Amount of items that will be processed in each batch of this task. Batches are executed until there is no more items to process or until the timeout is reached.')"
    />

    <form-group-timeout v-show="wants('timeout')"
                        namespace="timeout"
                        :column-label="$i18n.t('Timeout')"
                        :text="$i18n.t('Maximum amount of time this task can run.')"
    />

    <form-group-window v-show="wants('window')"
                       namespace="window"
                       :column-label="$i18n.t('Window')"
                       :text="$i18n.t('Window to apply the job to. In the case of a deletion, setting this to 7 days would delete affected data older than 7 days.')"
    />

    <form-group-history-batch v-show="wants('history_batch')"
                              namespace="history_batch"
                              :column-label="$i18n.t('History Batch')"
                              :text="$i18n.t('Amount of items that will be processed in each batch of this task. Batches are executed until there is no more items to process or until the timeout is reached.')"
    />

    <form-group-history-timeout v-show="wants('history_timeout')"
                                namespace="history_timeout"
                                :column-label="$i18n.t('History Timeout')"
                                :text="$i18n.t('Maximum amount of time this task can run.')"
    />

    <form-group-history-window v-show="wants('history_window')"
                               namespace="history_window"
                               :column-label="$i18n.t('History Window')"
                               :text="$i18n.t('Window to apply the job to. In the case of a deletion, setting this to 7 days would delete affected data older than 7 days.')"
    />

    <form-group-session-batch v-show="wants('session_batch')"
                              namespace="session_batch"
                              :column-label="$i18n.t('Session Batch')"
                              :text="$i18n.t('Amount of items that will be processed in each batch of this task. Batches are executed until there is no more items to process or until the timeout is reached.')"
    />

    <form-group-session-timeout v-show="wants('session_timeout')"
                                namespace="session_timeout"
                                :column-label="$i18n.t('Session Timeout')"
                                :text="$i18n.t('Maximum amount of time this task can run.')"
    />

    <form-group-session-window v-show="wants('session_window')"
                               namespace="session_window"
                               :column-label="$i18n.t('Session Window')"
                               :text="$i18n.t('Window to keep a sesson open.')"
    />

    <form-group-rotate v-show="wants('rotate')"
                       namespace="rotate"
                       :column-label="$i18n.t('Rotate')"
                       :text="$i18n.t('Enable or disable {logName} rotation (moving {logName}_history records to {logName}_archive)\nIf disabled, this task will delete from the {logName}_history table rather than the {logName}_archive.', { logName })"
    />

    <form-group-rotate-batch v-show="wants('rotate_batch')"
                             namespace="rotate_batch"
                             :column-label="$i18n.t('Rotate Batch')"
                             :text="$i18n.t('Amount of items that will be processed in each batch of this task. Batches are executed until there is no more items to process or until the timeout is reached.')"
    />

    <form-group-rotate-timeout v-show="wants('rotate_timeout')"
                               namespace="rotate_timeout"
                               :column-label="$i18n.t('Rotate Timeout')"
                               :text="$i18n.t('Maximum amount of time this task can run.')"
    />

    <form-group-rotate-window v-show="wants('rotate_window')"
                              namespace="rotate_window"
                              :column-label="$i18n.t('Rotate Window')"
                              :text="$i18n.t('Window to apply the job to. In the case of a deletion, setting this to 7 days would delete affected data older than 7 days.')"
    />

    <form-group-unreg-window v-show="wants('unreg_window')"
                             namespace="unreg_window"
                             :column-label="$i18n.t('Unreg Window')"
                             :text="$i18n.t('How long can a registered node be inactive before it becomes unregistered.')"
    />

    <form-group-delete-window v-show="wants('delete_window')"
                              namespace="delete_window"
                              :column-label="$i18n.t('Delete Window')"
                              :text="$i18n.t(`How long can an unregistered node be inactive before being deleted.\nThis shouldn't be used if you are using port-security.`)"
    />

    <form-group-delay v-show="wants('delay')"
                      namespace="delay"
                      :column-label="$i18n.t('Delay')"
                      :text="$i18n.t('Minimum gap before certificate expiration date (will the certificate expires in ...).')"
    />

    <form-group-certificates v-show="wants('certificates')"
                             namespace="certificates"
                             :column-label="$i18n.t('Certificates')"
                             :text="$i18n.t('SSL certificate(s) to monitor. Comma-separated list.')"
    />

    <form-group-process-switchranges v-show="wants('process_switchranges')"
                                     namespace="process_switchranges"
                                     :column-label="$i18n.t('Process switchranges')"
                                     :text="$i18n.t('Whether or not a switch range should be expanded to process each of its IPs.')"
                                     enabled-value="enabled"
                                     disabled-value="disabled"
    />

    <form-group-voip v-show="wants('voip')"
                     namespace="voip"
                     :column-label="$i18n.t('Process switchranges')"
                     :text="$i18n.t('Whether or not the VoIP devices should be handled by this maintenance task.')"
                     enabled-value="enabled"
                     disabled-value="disabled"
    />

    <form-group-kafka-brokers v-show="wants('kafka_brokers')"
                     namespace="kafka_brokers"
                     :column-label="$i18n.t('Kafka Brokers')"
                     :text="$i18n.t('Kafka Brokers.')"
    />

    <form-group-kafka-pass v-show="wants('kafka_pass')"
                     namespace="kafka_pass"
                     :column-label="$i18n.t('Kafka Password')"
                     :text="$i18n.t('Kafka Password.')"
    />

    <form-group-kafka-user v-show="wants('kafka_user')"
                     namespace="kafka_user"
                     :column-label="$i18n.t('Kafka User')"
                     :text="$i18n.t('Kafka User.')"
    />

    <form-group-read-topic v-show="wants('read_topic')"
                     namespace="read_topic"
                     :column-label="$i18n.t('Read Topic')"
                     :text="$i18n.t('Read Topic.')"
    />

    <form-group-write-topic v-show="wants('write_topic')"
                     namespace="write_topic"
                     :column-label="$i18n.t('Write Topic')"
                     :text="$i18n.t('Send Topic.')"
    />

    <form-group-uuid v-show="wants('uuid')"
                     namespace="uuid"
                     :column-label="$i18n.t('UUID')"
                     :text="$i18n.t('UUID.')"
    />

    <form-group-group-id v-show="wants('group_id')"
                     namespace="group_id"
                     :column-label="$i18n.t('Kafka Group ID')"
                     :text="$i18n.t('Kafka Group ID.')"
    />

    <form-group-filter-events v-show="wants('filter_events')"
                     namespace="filter_events"
                     :column-label="$i18n.t('Filter Events')"
                     :text="$i18n.t('Filter Events.')"
                     enabled-value="enabled"
                     disabled-value="disabled"
    />

    <form-group-heuristics v-show="wants('heuristics')"
                     namespace="heuristics"
                     :column-label="$i18n.t('Heuristics')"
                     :text="$i18n.t('Heuristics.')"
                     enabled-value="enabled"
                     disabled-value="disabled"
    />

    <form-group-fingerprint v-show="wants('fingerprint')"
                     namespace="fingerprint"
                     :column-label="$i18n.t('Enable Fingerprinting')"
                     :text="$i18n.t('Fingerprint.')"
                     enabled-value="enabled"
                     disabled-value="disabled"
    />

    <form-group-fingerprint-networks v-show="wants('fingerprint_networks')"
                     namespace="fingerprint_networks"
                     :column-label="$i18n.t('Networks where Fingerprinting in enabled')"
                     :text="$i18n.t('Fingerprint.')"
    />

    <form-group-fingerprint-cache-expiration v-show="wants('fingerprint_cache_expiration')"
                     namespace="fingerprint_cache_expiration"
                     :column-label="$i18n.t('Fingerprint Cache Expiration')"
                     :text="$i18n.t('Fingerprint Cache Expiration')"
    />

    <form-group-read-kafka v-show="wants('read_kafka')"
                     namespace="read_kafka"
                     :column-label="$i18n.t('Read flows from Kafka')"
                     :text="$i18n.t('Read the flows of the read topic, written by the Fingerbank collector or, in a cluster, by pfflow_receiver.')"
                     enabled-value="enabled"
                     disabled-value="disabled"
    />

    <form-group-write-kafka v-show="wants('write_kafka')"
                     namespace="write_kafka"
                     :column-label="$i18n.t('Write network events to Kafka')"
                     :text="$i18n.t('Write the network events to the write topic.')"
                     enabled-value="enabled"
                     disabled-value="disabled"
    />

    <form-group-store-events v-show="wants('store_events')"
                     namespace="store_events"
                     :column-label="$i18n.t('Store network communications')"
                     :text="$i18n.t('Store the network communications and the flow exporters in the database (Status > Network Communication, Status > Flow Exporters).')"
                     enabled-value="enabled"
                     disabled-value="disabled"
    />

    <form-group-store-events-scope v-show="wants('store_events_scope')"
                     namespace="store_events_scope"
                     :column-label="$i18n.t('Stored communications')"
                     :text="$i18n.t('Which communications are stored: all (every flow with a MAC address), known (a side is a node of PacketFence) or registered (a side is a registered node).')"
    />

    <form-group-store-events-max-rows v-show="wants('store_events_max_rows')"
                     namespace="store_events_max_rows"
                     :column-label="$i18n.t('Maximum stored communications')"
                     :text="$i18n.t('No new communication is stored while the table holds more rows (0: no limit).')"
    />

    <form-group-sflow-listen v-show="wants('sflow_listen')"
                     namespace="sflow_listen"
                     :column-label="$i18n.t('sFlow listen addresses')"
                     :text="$i18n.t('Receive sFlow on these ip:port addresses (comma-separated). In a cluster, 0.0.0.0 stands for the addresses of the member, not the virtual IPs. Must not be a port of the Fingerbank collector (6343) when the collector runs on this server, or in a cluster.')"
    />

    <form-group-netflow-listen v-show="wants('netflow_listen')"
                     namespace="netflow_listen"
                     :column-label="$i18n.t('NetFlow/IPFIX listen addresses')"
                     :text="$i18n.t('Receive NetFlow v5, v9 and IPFIX on these ip:port addresses (comma-separated). Must not be a port of the Fingerbank collector (2055, 4739) when the collector runs on this server, or in a cluster.')"
    />

    <form-group-output v-show="wants('output')"
                     namespace="output"
                     :column-label="$i18n.t('Output')"
                     :text="$i18n.t('Where the flows go: direct (to the pfflow task of this server), kafka (to the read topic of the pfflow task) or automatic (kafka in a cluster, direct otherwise).')"
    />

    <form-group-health-port v-show="wants('health_port')"
                     namespace="health_port"
                     :column-label="$i18n.t('Health port')"
                     :text="$i18n.t('TCP port pfudpproxy checks, in a cluster, to know the receiver runs on a member.')"
    />

  </base-form>
</template>
<script>
import {computed, toRefs} from '@vue/composition-api'
import {BaseForm} from '@/components/new/'
import {pfSchedulesList as schedulesOptions} from '@/globals/pfSchedules'
import schemaFn from '../schema'
import {
  FormGroupBatch,
  FormGroupCertificates,
  FormGroupDelay,
  FormGroupDeleteWindow,
  FormGroupDescription,
  FormGroupHistoryBatch,
  FormGroupHistoryTimeout,
  FormGroupHistoryWindow,
  FormGroupIdentifier,
  FormGroupProcessSwitchranges,
  FormGroupRotate,
  FormGroupRotateBatch,
  FormGroupRotateTimeout,
  FormGroupRotateWindow,
  FormGroupSchedule,
  FormGroupSessionBatch,
  FormGroupSessionTimeout,
  FormGroupSessionWindow,
  FormGroupStatus,
  FormGroupTimeout,
  FormGroupUnregWindow,
  FormGroupVoip,
  FormGroupWindow,
  FormGroupKafkaBrokers,
  FormGroupKafkaPass,
  FormGroupKafkaUser,
  FormGroupReadTopic,
  FormGroupWriteTopic,
  FormGroupUuid,
  FormGroupGroupId,
  FormGroupFingerprint,
  FormGroupFingerprintNetworks,
  FormGroupFingerprintCacheExpiration,
  FormGroupFilterEvents,
  FormGroupHeuristics,
  FormGroupReadKafka,
  FormGroupWriteKafka,
  FormGroupStoreEvents,
  FormGroupStoreEventsScope,
  FormGroupStoreEventsMaxRows,
  FormGroupSflowListen,
  FormGroupNetflowListen,
  FormGroupOutput,
  FormGroupHealthPort
} from './'

const components = {
  BaseForm,

  FormGroupBatch,
  FormGroupCertificates,
  FormGroupDelay,
  FormGroupDeleteWindow,
  FormGroupDescription,
  FormGroupHistoryBatch,
  FormGroupHistoryTimeout,
  FormGroupHistoryWindow,
  FormGroupIdentifier,
  FormGroupSchedule,
  FormGroupProcessSwitchranges,
  FormGroupRotate,
  FormGroupRotateBatch,
  FormGroupRotateTimeout,
  FormGroupRotateWindow,
  FormGroupSessionBatch,
  FormGroupSessionTimeout,
  FormGroupSessionWindow,
  FormGroupStatus,
  FormGroupTimeout,
  FormGroupUnregWindow,
  FormGroupVoip,
  FormGroupWindow,
  FormGroupKafkaBrokers,
  FormGroupKafkaPass,
  FormGroupKafkaUser,
  FormGroupReadTopic,
  FormGroupWriteTopic,
  FormGroupUuid,
  FormGroupGroupId,
  FormGroupFingerprint,
  FormGroupFingerprintNetworks,
  FormGroupFingerprintCacheExpiration,
  FormGroupFilterEvents,
  FormGroupHeuristics,
  FormGroupReadKafka,
  FormGroupWriteKafka,
  FormGroupStoreEvents,
  FormGroupStoreEventsScope,
  FormGroupStoreEventsMaxRows,
  FormGroupSflowListen,
  FormGroupNetflowListen,
  FormGroupOutput,
  FormGroupHealthPort
}

export const props = {
  id: {
    type: String
  },
  form: {
    type: Object
  },
  meta: {
    type: Object
  },
  isLoading: {
    type: Boolean,
    default: false
  }
}

export const setup = (props) => {

  const {
    id,
    meta
  } = toRefs(props)

  const schema = computed(() => schemaFn(props))

  const wanted = computed(() => {
    return [...(new Set(Object.keys(meta.value)))].sort((a, b) => a.localeCompare(b))
  })

  const wants = (key) => wanted.value.includes(key)

  const logName = computed(() => {
    switch (id.value) {
      case 'ip4log_cleanup':
        return 'ip4log' // break
      case 'ip6log_cleanup':
        return 'ip6log' // break
      default:
        return 'log'
    }
  })

  return {
    schema,
    wants,
    logName,
    schedulesOptions
  }
}

// @vue/component
export default {
  name: 'the-form',
  inheritAttrs: false,
  components,
  props,
  setup
}
</script>


<script setup>
import { computed, ref, watch } from 'vue'

const props = defineProps({
  approval: { type: Object, required: true },
  disabled: { type: Boolean, default: false },
  busy: { type: Boolean, default: false },
})

const emit = defineEmits(['decide'])

const expectedVersion = ref(1)
const acknowledged = ref(false)

watch(
  () => props.approval.expectedVersion,
  (value) => {
    if (typeof value === 'number') expectedVersion.value = value
  },
  { immediate: true },
)

const STATUS_LABELS = {
  pending: '待审批',
  approved: '已批准',
  rejected: '已拒绝',
  expired: '已过期',
}

const statusText = computed(() => STATUS_LABELS[props.approval.status] || props.approval.status)

const actionable = computed(
  () =>
    !props.disabled &&
    !props.busy &&
    props.approval.status === 'pending' &&
    acknowledged.value &&
    expectedVersion.value >= 0,
)

function decide(approved) {
  if (!actionable.value) return
  emit('decide', { approved, expectedVersion: Number(expectedVersion.value) })
}
</script>

<template>
  <section class="card approval" aria-labelledby="approval-title">
    <h2 id="approval-title">人工审批</h2>
    <div class="warning" role="alert">
      <strong>模拟变更审批：</strong>
      批准后仅由离线模拟器执行 restart-pod，不触碰真实生产环境。
    </div>
    <dl class="meta">
      <dt>审批单</dt>
      <dd>{{ approval.approvalId }}</dd>
      <dt>状态</dt>
      <dd>{{ statusText }}</dd>
      <dt>资源版本</dt>
      <dd>{{ approval.expectedVersion }}</dd>
    </dl>

    <template v-if="approval.status === 'pending'">
      <div class="field">
        <label for="approval-version">确认资源版本 expected_version</label>
        <input id="approval-version" v-model.number="expectedVersion" type="number" min="0" />
      </div>
      <label class="ack">
        <input v-model="acknowledged" type="checkbox" />
        <span>我已知晓这是<b>模拟变更</b>，批准后不会影响真实环境</span>
      </label>
      <div class="actions">
        <button
          type="button"
          class="danger"
          :disabled="!actionable"
          @click="decide(true)"
        >
          批准执行
        </button>
        <button
          type="button"
          :disabled="!actionable"
          @click="decide(false)"
        >
          拒绝
        </button>
      </div>
    </template>
    <p v-else class="note">该审批已处理完毕（{{ statusText }}）。</p>
  </section>
</template>

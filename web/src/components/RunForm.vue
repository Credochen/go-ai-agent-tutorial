<script setup>
import { computed, reactive } from 'vue'

const emit = defineEmits(['submit'])

const KINDS = [
  { value: 'knowledge_qa', label: '知识问答', hint: '检索授权知识库并引用证据回答' },
  { value: 'ops_diagnosis', label: '只读诊断', hint: '调用三个只读模拟工具收集证据' },
  { value: 'simulated_change', label: '模拟变更', hint: '需要人工审批的模拟变更（不触碰真实环境）' },
]

const SCENARIOS = ['cpu', 'pod-restart', 'conntrack', 'db-connections', 'missing-metrics']

const form = reactive({
  kind: 'knowledge_qa',
  query: '',
  topK: 5,
  scenario: 'cpu',
  resourceId: 'pod/api',
  action: 'restart-pod',
  expectedVersion: 1,
})

const error = computed(() => {
  if (form.kind === 'knowledge_qa' && form.query.trim() === '') return '请输入问题'
  if (form.kind === 'simulated_change' && form.resourceId.trim() === '') return '请输入资源 ID'
  if (form.kind === 'simulated_change' && form.expectedVersion < 0) return '期望版本不能为负数'
  return ''
})

const inputPayload = computed(() => {
  if (form.kind === 'knowledge_qa') {
    return { query: form.query.trim(), top_k: Number(form.topK) }
  }
  if (form.kind === 'ops_diagnosis') {
    return { scenario: form.scenario }
  }
  return {
    resource_id: form.resourceId.trim(),
    action: form.action,
    expected_version: Number(form.expectedVersion),
  }
})

function submit() {
  if (error.value !== '') return
  emit('submit', { kind: form.kind, input: inputPayload.value })
}
</script>

<template>
  <section class="card" aria-labelledby="run-form-title">
    <h2 id="run-form-title">发起任务</h2>
    <div class="kind-tabs" role="radiogroup" aria-label="任务类型">
      <label
        v-for="item in KINDS"
        :key="item.value"
        class="kind-tab"
        :class="{ active: form.kind === item.value }"
      >
        <input v-model="form.kind" type="radio" name="kind" :value="item.value" />
        <span class="kind-name">{{ item.label }}</span>
        <span class="kind-hint">{{ item.hint }}</span>
      </label>
    </div>

    <div v-if="form.kind === 'knowledge_qa'" class="field">
      <label for="query">问题</label>
      <textarea id="query" v-model="form.query" rows="3" placeholder="例如：CPU throttling 怎么处理"></textarea>
      <label for="top-k">引用条数 top_k（0-8）</label>
      <input id="top-k" v-model.number="form.topK" type="number" min="0" max="8" />
    </div>

    <div v-else-if="form.kind === 'ops_diagnosis'" class="field">
      <label for="scenario">诊断场景</label>
      <select id="scenario" v-model="form.scenario">
        <option v-for="item in SCENARIOS" :key="item" :value="item">{{ item }}</option>
      </select>
      <p class="note">只读诊断不会创建审批，也不会触发任何变更。</p>
    </div>

    <div v-else class="field">
      <div class="warning" role="alert">
        <strong>模拟变更警示：</strong>
        该操作仅调用离线模拟器，不会影响真实生产环境；执行前需要具有
        <code>change:approve</code> 权限的审批人人工批准。
      </div>
      <label for="resource-id">资源 ID</label>
      <input id="resource-id" v-model="form.resourceId" type="text" />
      <label for="action">操作</label>
      <select id="action" v-model="form.action">
        <option value="restart-pod">restart-pod</option>
      </select>
      <label for="expected-version">期望版本 expected_version</label>
      <input id="expected-version" v-model.number="form.expectedVersion" type="number" min="0" />
    </div>

    <p v-if="error" class="error" role="alert">{{ error }}</p>
    <button type="button" class="primary" :disabled="error !== ''" @click="submit">
      创建任务
    </button>
  </section>
</template>

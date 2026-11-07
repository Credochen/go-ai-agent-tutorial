<script setup>
import { computed } from 'vue'

const props = defineProps({
  session: { type: Object, required: true },
})

const STATUS_LABELS = {
  queued: '排队中',
  running: '执行中',
  waiting_approval: '等待审批',
  succeeded: '已成功',
  failed: '已失败',
  rejected: '已拒绝',
  cancelled: '已取消',
}

const statusText = computed(() => STATUS_LABELS[props.session.run?.status] || props.session.status || '未知')

const parsedOutput = computed(() => {
  const raw = props.session.run?.output
  if (raw === undefined || raw === null || raw === '') return null
  try {
    return JSON.parse(raw)
  } catch {
    return null
  }
})

const citations = computed(() => {
  const output = parsedOutput.value
  if (!output || !Array.isArray(output.citations)) return []
  return output.citations
})

const toolTraces = computed(() => {
  const output = parsedOutput.value
  if (!output || !Array.isArray(output.tool_traces)) return []
  return output.tool_traces
})

const usage = computed(() => props.session.run?.usage || null)

const steps = computed(() => props.session.run?.steps || [])

function pretty(value) {
  return JSON.stringify(value, null, 2)
}
</script>

<template>
  <section class="card" aria-labelledby="run-detail-title">
    <header class="run-header">
      <h2 id="run-detail-title">任务详情</h2>
      <span class="badge" :class="'status-' + (session.run?.status || session.status)">{{ statusText }}</span>
    </header>

    <p v-if="session.connected === 'reconnecting'" class="reconnect" role="status">
      连接已断开，正在自动重连并从事件 {{ session.lastEventId }} 重放……
    </p>

    <dl class="meta">
      <dt>Run ID</dt>
      <dd>{{ session.runId }}</dd>
      <dt>类型</dt>
      <dd>{{ session.kind }}</dd>
      <dt v-if="session.run?.failure_kind">稳定失败原因</dt>
      <dd v-if="session.run?.failure_kind" class="error">{{ session.run.failure_kind }}</dd>
    </dl>

    <h3>事件流</h3>
    <ol class="event-list" aria-label="事件流">
      <li v-if="session.events.length === 0" class="empty">暂无事件</li>
      <li v-for="(event, index) in session.events" :key="event.id ?? event.type + '-' + index">
        <span class="event-id">#{{ event.id }}</span>
        <span class="event-type">{{ event.type }}</span>
        <span v-if="event.data && event.data !== 'null'" class="event-data">{{ event.data }}</span>
      </li>
    </ol>

    <template v-if="citations.length > 0">
      <h3>证据引用</h3>
      <ul class="citation-list">
        <li v-for="(citation, index) in citations" :key="index">
          {{ citation.document_id }}:{{ citation.version }}（{{ citation.section }}）
          <blockquote v-if="citation.quote">{{ citation.quote }}</blockquote>
        </li>
      </ul>
    </template>

    <template v-if="toolTraces.length > 0">
      <h3>工具轨迹</h3>
      <ul class="tool-list">
        <li v-for="(trace, index) in toolTraces" :key="index">
          <span class="tool-name">{{ trace.tool }}</span>
          <span v-if="trace.simulated" class="simulated">模拟数据</span>
        </li>
      </ul>
    </template>

    <template v-if="steps.length > 0">
      <h3>执行步骤</h3>
      <table class="steps-table">
        <thead>
          <tr>
            <th scope="col">步骤</th>
            <th scope="col">状态</th>
            <th scope="col">错误</th>
            <th scope="col">证据</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="step in steps" :key="step.step_id">
            <td>{{ step.step_id }}</td>
            <td :class="step.status === 'failed' ? 'error' : ''">{{ step.status }}</td>
            <td>{{ step.error_kind || '—' }}</td>
            <td>
              <details v-if="step.evidence">
                <summary>查看</summary>
                <pre>{{ pretty(step.evidence) }}</pre>
              </details>
              <span v-else>—</span>
            </td>
          </tr>
        </tbody>
      </table>
    </template>

    <template v-if="parsedOutput">
      <h3>结果输出</h3>
      <pre class="output">{{ pretty(parsedOutput) }}</pre>
    </template>

    <template v-if="usage">
      <h3>用量与成本</h3>
      <p class="usage">
        Prompt {{ usage.prompt_tokens }} tokens / Completion {{ usage.completion_tokens }} tokens /
        共 {{ usage.total_tokens }} tokens，成本 {{ usage.cost }}。
      </p>
    </template>
  </section>
</template>

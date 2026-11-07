<script setup>
import { computed, reactive, ref } from 'vue'
import RunForm from './components/RunForm.vue'
import RunDetail from './components/RunDetail.vue'
import ApprovalPanel from './components/ApprovalPanel.vue'
import {
  createRun,
  decideApproval,
  getRun,
  listTools,
  runEventLoop,
} from './api.js'

// API Key 仅保存在组件内存中：刷新页面即丢失，不写入
// localStorage/sessionStorage，也不拼进任何 URL。
const apiKey = ref('')
const baseUrl = ref('')
const tools = ref([])
const sessions = reactive([])
const activeIndex = ref(-1)
const globalError = ref('')
const busy = ref(false)

const config = computed(() => ({ baseUrl: baseUrl.value, apiKey: apiKey.value }))
const activeSession = computed(() => sessions[activeIndex.value] || null)
const activeApproval = computed(() => {
  const session = activeSession.value
  if (!session || !session.approvalId) return null
  return {
    approvalId: session.approvalId,
    status: session.approvalStatus || 'pending',
    expectedVersion: session.expectedVersion ?? 1,
  }
})

const pendingCount = computed(
  () => sessions.filter((item) => item.approvalStatus === 'pending').length,
)

let keySequence = 0

async function loadTools() {
  if (apiKey.value.trim() === '') return
  globalError.value = ''
  try {
    tools.value = await listTools(config.value)
  } catch (error) {
    tools.value = []
    globalError.value = `工具目录加载失败：${error.code}（HTTP ${error.status}）`
  }
}

function newIdempotencyKey() {
  keySequence += 1
  const random = globalThis.crypto?.randomUUID?.() ?? Math.random().toString(36).slice(2)
  return `web-${keySequence}-${random}`
}

async function submitRun({ kind, input }) {
  globalError.value = ''
  busy.value = true
  try {
    const created = await createRun(config.value, {
      kind,
      input,
      idempotencyKey: newIdempotencyKey(),
    })
    if (tools.value.length === 0) await loadTools()
    const session = reactive({
      runId: created.run_id,
      approvalId: created.approval_id || '',
      approvalStatus: created.approval_id ? 'pending' : '',
      expectedVersion: kind === 'simulated_change' ? input.expected_version : null,
      kind,
      status: created.status,
      connected: 'connecting',
      lastEventId: 0,
      events: [],
      run: null,
      controller: new AbortController(),
    })
    sessions.unshift(session)
    activeIndex.value = 0
    await refreshRun(session)
    watchSession(session)
  } catch (error) {
    globalError.value = `创建任务失败：${error.code}（HTTP ${error.status}）`
  } finally {
    busy.value = false
  }
}

async function refreshRun(session) {
  try {
    const run = await getRun(config.value, session.runId)
    session.run = run
    session.status = run.status
  } catch {
    // 详情刷新失败时保留现有数据，SSE 循环会继续重试。
  }
}

function watchSession(session) {
  runEventLoop(
    config.value,
    session.runId,
    {
      onEvent: (event) => {
        session.events.push(event)
        if (event.id !== null) session.lastEventId = event.id
        if (event.type.startsWith('run.')) session.status = event.type.slice(4)
      },
      onStatus: (status) => {
        session.connected = status
      },
    },
    { signal: session.controller.signal },
  ).finally(() => {
    session.connected = 'closed'
    void refreshRun(session)
  })
}

async function decide({ approved, expectedVersion }) {
  const session = activeSession.value
  if (!session || !session.approvalId) return
  globalError.value = ''
  busy.value = true
  try {
    const approval = await decideApproval(config.value, session.approvalId, {
      approved,
      expectedVersion,
    })
    session.approvalStatus = approval.status
    await refreshRun(session)
  } catch (error) {
    globalError.value = `审批失败：${error.code}（HTTP ${error.status}）`
    await refreshRun(session)
  } finally {
    busy.value = false
  }
}

function selectSession(index) {
  activeIndex.value = index
}
</script>

<template>
  <div class="workbench">
    <header class="topbar">
      <h1>Agent 工作台</h1>
      <p class="subtitle">知识问答 · 只读诊断 · 模拟变更（密钥仅保存在当前页面内存）</p>
    </header>

    <section class="card" aria-labelledby="connection-title">
      <h2 id="connection-title">连接</h2>
      <div class="field">
        <label for="api-key">API Key（X-API-Key 请求头，不落盘）</label>
        <input
          id="api-key"
          v-model="apiKey"
          type="password"
          autocomplete="off"
          placeholder="例如 local-requester"
          @change="loadTools"
        />
        <label for="base-url">API 基址（留空使用同源 / 开发代理）</label>
        <input id="base-url" v-model="baseUrl" type="text" placeholder="" />
      </div>
      <p v-if="tools.length > 0" class="note">
        当前身份可见 {{ tools.length }} 个只读工具：
        {{ tools.map((tool) => tool.name).join('、') }}。
      </p>
      <p v-else class="note">填写 API Key 后自动加载可见工具目录。</p>
    </section>

    <p v-if="globalError" class="error banner" role="alert">{{ globalError }}</p>

    <div class="layout">
      <div class="column">
        <RunForm :disabled="apiKey.trim() === '' || busy" @submit="submitRun" />
        <section v-if="sessions.length > 0" class="card" aria-labelledby="session-list-title">
          <h2 id="session-list-title">
            任务列表
            <span v-if="pendingCount > 0" class="badge pending">{{ pendingCount }} 个待审批</span>
          </h2>
          <ul class="session-list">
            <li
              v-for="(session, index) in sessions"
              :key="session.runId"
              :class="{ active: index === activeIndex }"
            >
              <button type="button" @click="selectSession(index)">
                <span class="session-kind">{{ session.kind }}</span>
                <span class="badge" :class="'status-' + session.status">{{ session.status }}</span>
                <span class="session-id">{{ session.runId }}</span>
              </button>
            </li>
          </ul>
        </section>
      </div>

      <div class="column">
        <template v-if="activeSession">
          <RunDetail :session="activeSession" />
          <ApprovalPanel
            v-if="activeApproval"
            :approval="activeApproval"
            :busy="busy"
            @decide="decide"
          />
        </template>
        <section v-else class="card empty-state" aria-live="polite">
          <h2>暂无任务</h2>
          <p>填写 API Key 后，从左侧选择一条路径创建第一个任务。</p>
        </section>
      </div>
    </div>
  </div>
</template>

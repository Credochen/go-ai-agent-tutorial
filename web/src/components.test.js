import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import RunForm from './components/RunForm.vue'
import RunDetail from './components/RunDetail.vue'
import ApprovalPanel from './components/ApprovalPanel.vue'

describe('RunForm', () => {
  it('默认选中知识问答且提交按钮可用', () => {
    const wrapper = mount(RunForm)
    const radio = wrapper.find('input[type="radio"][value="knowledge_qa"]')
    expect(radio.element.checked).toBe(true)
    expect(wrapper.find('button.primary').attributes('disabled')).toBeFalsy()
  })

  it('知识问答为空问题时禁用提交', async () => {
    const wrapper = mount(RunForm)
    await wrapper.find('textarea#query').setValue('')
    expect(wrapper.find('button.primary').attributes('disabled')).toBeDefined()
    expect(wrapper.find('.error').text()).toContain('请输入问题')
  })

  it('提交知识问答时构造 query 与 top_k', async () => {
    const wrapper = mount(RunForm)
    await wrapper.find('textarea#query').setValue('CPU throttling 怎么处理')
    await wrapper.find('input#top-k').setValue('3')
    await wrapper.find('button.primary').trigger('click')
    const emitted = wrapper.emitted('submit')
    expect(emitted).toHaveLength(1)
    expect(emitted[0][0]).toEqual({
      kind: 'knowledge_qa',
      input: { query: 'CPU throttling 怎么处理', top_k: 3 },
    })
  })

  it('切换到只读诊断时展示场景选择且无审批警示', async () => {
    const wrapper = mount(RunForm)
    await wrapper.find('input[type="radio"][value="ops_diagnosis"]').setValue(true)
    expect(wrapper.find('select#scenario').exists()).toBe(true)
    expect(wrapper.find('.warning').exists()).toBe(false)
    await wrapper.find('button.primary').trigger('click')
    expect(wrapper.emitted('submit')[0][0]).toEqual({
      kind: 'ops_diagnosis',
      input: { scenario: 'cpu' },
    })
  })

  it('模拟变更必须显示警示并提交资源字段', async () => {
    const wrapper = mount(RunForm)
    await wrapper.find('input[type="radio"][value="simulated_change"]').setValue(true)
    const warning = wrapper.find('.warning')
    expect(warning.exists()).toBe(true)
    expect(warning.text()).toContain('模拟变更')
    await wrapper.find('input#resource-id').setValue('pod/api')
    await wrapper.find('input#expected-version').setValue('2')
    await wrapper.find('button.primary').trigger('click')
    expect(wrapper.emitted('submit')[0][0]).toEqual({
      kind: 'simulated_change',
      input: { resource_id: 'pod/api', action: 'restart-pod', expected_version: 2 },
    })
  })

  it('模拟变更缺少资源 ID 时禁止提交', async () => {
    const wrapper = mount(RunForm)
    await wrapper.find('input[type="radio"][value="simulated_change"]').setValue(true)
    await wrapper.find('input#resource-id').setValue('')
    expect(wrapper.find('button.primary').attributes('disabled')).toBeDefined()
  })
})

describe('ApprovalPanel', () => {
  const baseApproval = { approvalId: 'approval-1', status: 'pending', expectedVersion: 3 }

  it('未勾选确认前按钮禁用', () => {
    const wrapper = mount(ApprovalPanel, { props: { approval: baseApproval } })
    expect(wrapper.find('button.danger').attributes('disabled')).toBeDefined()
  })

  it('勾选确认后批准事件携带确认的版本', async () => {
    const wrapper = mount(ApprovalPanel, { props: { approval: baseApproval } })
    await wrapper.find('input[type="checkbox"]').setValue(true)
    await wrapper.find('button.danger').trigger('click')
    expect(wrapper.emitted('decide')).toEqual([[{ approved: true, expectedVersion: 3 }]])
  })

  it('拒绝也需要确认勾选', async () => {
    const wrapper = mount(ApprovalPanel, { props: { approval: baseApproval } })
    await wrapper.find('input[type="checkbox"]').setValue(true)
    const buttons = wrapper.findAll('button')
    await buttons[buttons.length - 1].trigger('click')
    expect(wrapper.emitted('decide')).toEqual([[{ approved: false, expectedVersion: 3 }]])
  })

  it('已处理的审批不显示操作按钮', () => {
    const wrapper = mount(ApprovalPanel, {
      props: { approval: { ...baseApproval, status: 'approved' } },
    })
    expect(wrapper.find('button.danger').exists()).toBe(false)
    expect(wrapper.text()).toContain('已批准')
  })

  it('始终显示模拟变更警示', () => {
    const wrapper = mount(ApprovalPanel, { props: { approval: baseApproval } })
    expect(wrapper.find('.warning').text()).toContain('模拟变更')
  })
})

describe('RunDetail', () => {
  const session = {
    runId: 'run-1',
    kind: 'ops_diagnosis',
    status: 'succeeded',
    connected: 'closed',
    lastEventId: 3,
    events: [
      { id: 1, type: 'run.created', data: '' },
      { id: 2, type: 'run.started', data: '' },
      { id: 3, type: 'run.succeeded', data: '{"answer":"ok"}' },
    ],
    run: {
      run_id: 'run-1',
      status: 'succeeded',
      failure_kind: '',
      usage: { prompt_tokens: 3, completion_tokens: 2, total_tokens: 5, cost: 0 },
      steps: [
        { step_id: 'tool-1-query_prometheus', status: 'succeeded', error_kind: '', evidence: '{"simulated":true}' },
      ],
      output: JSON.stringify({
        answer: 'ok',
        simulated: true,
        tool_traces: [{ tool: 'query_prometheus', simulated: true }],
      }),
    },
  }

  it('渲染状态、事件流、工具轨迹与用量', () => {
    const wrapper = mount(RunDetail, { props: { session } })
    expect(wrapper.find('.badge.status-succeeded').text()).toBe('已成功')
    expect(wrapper.findAll('.event-list li')).toHaveLength(3)
    expect(wrapper.text()).toContain('query_prometheus')
    expect(wrapper.text()).toContain('模拟数据')
    expect(wrapper.text()).toContain('共 5 tokens')
  })

  it('断线重连时显示重放提示', () => {
    const wrapper = mount(RunDetail, {
      props: { session: { ...session, connected: 'reconnecting' } },
    })
    expect(wrapper.find('.reconnect').text()).toContain('3')
  })

  it('失败 Run 显示稳定失败原因', () => {
    const wrapper = mount(RunDetail, {
      props: {
        session: {
          ...session,
          status: 'failed',
          run: { ...session.run, status: 'failed', failure_kind: 'timeout' },
        },
      },
    })
    expect(wrapper.text()).toContain('timeout')
  })

  it('空状态显示暂无事件提示', () => {
    const wrapper = mount(RunDetail, {
      props: {
        session: {
          ...session,
          events: [],
          run: { ...session.run, steps: [], output: '', usage: null },
        },
      },
    })
    expect(wrapper.find('.event-list li.empty').text()).toBe('暂无事件')
  })

  it('注入式文本以纯文本渲染，不会被解析为 HTML', () => {
    const injection = '<img src=x onerror=alert(1)>'
    const wrapper = mount(RunDetail, {
      props: {
        session: {
          ...session,
          run: {
            ...session.run,
            output: JSON.stringify({ answer: injection }),
          },
        },
      },
    })
    expect(wrapper.find('img').exists()).toBe(false)
    expect(wrapper.text()).toContain(injection)
  })
})

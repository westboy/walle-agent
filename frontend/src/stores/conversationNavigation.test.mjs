import assert from 'node:assert/strict'
import { registerHooks } from 'node:module'
import { extname } from 'node:path'
import test from 'node:test'
import { createPinia, setActivePinia } from 'pinia'

const api = { ChatService: {}, ProjectService: {}, Events: {}, RunResultService: {} }
const mockApi = `export const { ChatService, ProjectService, Events, RunResultService } = globalThis[Symbol.for('walle.navigation.tests')];
  export const CompareService = {}, SkillService = {}, Dialogs = {}, FileService = {}, ConfigService = {};`
globalThis[Symbol.for('walle.navigation.tests')] = api
const hooks = registerHooks({
  resolve(specifier, context, next) {
    if (specifier === '@/api') {
      return { url: `data:text/javascript,${encodeURIComponent(mockApi)}`, shortCircuit: true }
    }
    if ((specifier.startsWith('./') || specifier.startsWith('../')) && !extname(specifier) && context.parentURL?.includes('/src/')) {
      return next(`${specifier}.ts`, context)
    }
    return next(specifier, context)
  },
})
const { useConversationStore } = await import('./conversation.ts')
const { useProjectStore } = await import('./project.ts')
const { groupConversationsForNavigation } = await import('./conversationNavigation.ts')
hooks.deregister()
delete globalThis[Symbol.for('walle.navigation.tests')]

function row(id, projectId = '', { pinned = false, day = 1, workspaceMode = 'unbound' } = {}) {
  return { id, projectId, pinned, updatedAt: new Date(Date.UTC(2026, 0, day)).toISOString(), workspaceMode }
}

function setup(rows, projects) {
  setActivePinia(createPinia())
  api.ChatService.ListConversationPage = async (request = {}) => {
    const scope = request.scope || 'dialogues'
    const query = String(request.query || '').toLowerCase()
    const filtered = rows.filter((row) => {
      if (scope === 'project') return row.projectId === request.projectId
      if (scope === 'dialogues') return !row.projectId
      if (scope === 'recent_visible') return !row.projectId || (request.projectIds || []).includes(row.projectId)
      if (scope === 'search') return String(row.title || '').toLowerCase().includes(query)
      return true
    }).sort((a, b) => Number(b.pinned) - Number(a.pinned)
      || Date.parse(b.updatedAt) - Date.parse(a.updatedAt)
      || b.id.localeCompare(a.id))
    const limit = request.limit || 10
    const offset = request.cursor ? Number(request.cursor) : 0
    const items = filtered.slice(offset, offset + limit)
    const hasMore = offset + items.length < filtered.length
    return { items, nextCursor: hasMore ? String(offset + items.length) : '', hasMore }
  }
  api.ChatService.GetConversation = async (id) => rows.find((row) => row.id === id)
  api.ChatService.ListMessages = async () => []
  api.ChatService.GetConversationTitle = async () => '新对话'
  api.ProjectService.ListProjects = async () => projects
  return { conversations: useConversationStore(), projects: useProjectStore() }
}

function visibleIds(conversations) {
  return conversations.visibleConversations.map(({ id }) => id)
}

test('running conversations expose a stable sidebar status', async () => {
  const { conversations } = setup([{ ...row('running'), title: '运行中的对话' }, { ...row('idle'), title: '空闲对话' }], [])
  await conversations.loadConversations()
  await conversations.selectConversation('running')
  const pending = Promise.withResolvers()
  api.ChatService.SendMessage = () => pending.promise
  let onEvent
  api.Events.On = (_name, callback) => {
    onEvent = callback
    return () => {}
  }
  conversations.startListening()
  const sending = conversations.send('继续执行', 'model')
  assert.equal(conversations.isConversationRunning('running'), true)
  assert.equal(conversations.isConversationRunning('idle'), false)
  pending.resolve({ runId: 'run', assistantMessageId: 'message' })
  await sending
  assert.equal(conversations.isConversationRunning('running'), true)
  onEvent({ type: 'done', conversationId: 'running', messageId: 'message', runId: 'run', seq: 1, payload: {}, timestamp: Date.now() })
  assert.equal(conversations.isConversationRunning('running'), false)
  conversations.stopListening()
})

test('project running status aggregates only conversations in that project', async () => {
  const { conversations } = setup([
    { ...row('project-running', 'project-a'), title: '运行中的项目对话' },
    { ...row('project-idle', 'project-a'), title: '空闲的项目对话' },
    { ...row('other-project', 'project-b'), title: '其他项目对话' },
  ], [{ id: 'project-a' }, { id: 'project-b' }])
  await conversations.loadConversations()
  await conversations.ensureConversationGroupLoaded('project:project-a')
  await conversations.ensureConversationGroupLoaded('project:project-b')
  await conversations.selectConversation('project-running')

  const pending = Promise.withResolvers()
  api.ChatService.SendMessage = () => pending.promise
  let onEvent
  api.Events.On = (_name, callback) => {
    onEvent = callback
    return () => {}
  }
  conversations.startListening()
  const sending = conversations.send('继续执行', 'model')
  assert.equal(conversations.isProjectRunning('project-a'), true)
  assert.equal(conversations.isProjectRunning('project-b'), false)
  assert.equal(conversations.isProjectRunning('missing-project'), false)

  pending.resolve({ runId: 'run', assistantMessageId: 'message' })
  await sending
  onEvent({ type: 'done', conversationId: 'project-running', messageId: 'message', runId: 'run', seq: 1, payload: {}, timestamp: Date.now() })
  assert.equal(conversations.isProjectRunning('project-a'), false)
  conversations.stopListening()
})

test('first persisted request updates the originating project title even on failure', async () => {
  const rows = [{ ...row('project-chat', 'project'), title: '新对话' }, { ...row('other'), title: '保留' }]
  const { conversations } = setup(rows, [{ id: 'project' }])
  api.ChatService.GetConversationTitle = async () => '新对话'
  await conversations.loadConversations()
  await conversations.selectConversation('other')
  api.ChatService.ListMessages = async () => [
    { id: 'q', role: 'user', parts: [] }, { id: 'a', role: 'assistant', status: 'error', parts: [] },
  ]
  api.ChatService.GetConversationTitle = async id => {
    assert.equal(id, 'project-chat')
    return '梳理当前项目'
  }
  await conversations.reloadMessages('project-chat')
  assert.equal(conversations.activeId, 'other')
  assert.equal(conversations.visibleConversations.find(c => c.id === 'project-chat').title, '梳理当前项目')
  assert.equal(conversations.conversations.find(c => c.id === 'other').title, '保留')
})

test('a pending title query cannot overwrite a manual rename', async () => {
  const { conversations } = setup([{ ...row('c'), title: '新对话' }], [])
  api.ChatService.GetConversationTitle = async () => '新对话'
  await conversations.loadConversations()
  const pending = Promise.withResolvers()
  api.ChatService.GetConversationTitle = () => pending.promise
  api.ChatService.RenameConversation = async () => undefined
  const loading = conversations.reloadMessages('c')
  await conversations.renameConversation('c', '手动命名')
  pending.resolve('自动命名')
  await loading
  assert.equal(conversations.conversations[0].title, '手动命名')
})

test('bulk project toggle expands a partial selection before collapsing every open project', async () => {
  const { projects } = setup([], [{ id: 'project-a' }, { id: 'project-b' }])
  await projects.load()
  assert.equal(projects.allExpanded, false)
  projects.toggle('project-a')
  assert.equal(projects.allExpanded, false)

  projects.toggleAll()
  assert.equal(projects.allExpanded, true)
  assert.deepEqual([...projects.expanded].sort(), ['project-a', 'project-b'])

  projects.toggleAll()
  assert.equal(projects.allExpanded, false)
  assert.deepEqual([...projects.expanded], [])

  projects.toggleAll()
  projects.toggle('project-a')
  assert.equal(projects.allExpanded, false)
  projects.toggle('project-a')
  assert.equal(projects.allExpanded, true)
})

test('closed and stale project keys neither determine bulk state nor get removed by it', async () => {
  const { projects } = setup([], [
    { id: 'project-a' }, { id: 'project-b' }, { id: 'closed-project', closed: true },
  ])
  await projects.load()
  projects.expanded.add('project-a')
  projects.expanded.add('closed-project')
  projects.expanded.add('stale-project')
  assert.equal(projects.allExpanded, false)

  projects.toggleAll()
  assert.equal(projects.allExpanded, true)
  projects.toggleAll()
  assert.deepEqual([...projects.expanded].sort(), ['closed-project', 'stale-project'])
  assert.equal(projects.allExpanded, false)
})

test('bulk project toggle is a no-op when there are no open projects', async () => {
  const { projects } = setup([], [{ id: 'closed-project', closed: true }])
  await projects.load()
  projects.expanded.add('closed-project')
  projects.expanded.add('stale-project')
  assert.equal(projects.allExpanded, false)
  projects.toggleAll()
  assert.equal(projects.allExpanded, false)
  assert.deepEqual([...projects.expanded].sort(), ['closed-project', 'stale-project'])
})

test('bulk project state follows newly opened and closed projects', async () => {
  const { projects } = setup([], [{ id: 'project-a' }])
  await projects.load()
  projects.toggleAll()
  assert.equal(projects.allExpanded, true)

  projects.upsert({ id: 'project-b', closed: false })
  assert.equal(projects.allExpanded, false)
  projects.toggleAll()
  assert.equal(projects.allExpanded, true)
  projects.toggle('project-b')
  assert.equal(projects.allExpanded, false)

  api.ProjectService.CloseProject = async () => undefined
  await projects.close('project-b')
  assert.equal(projects.allExpanded, true)
  projects.upsert({ id: 'project-b', closed: false })
  assert.equal(projects.allExpanded, false)
  projects.upsert({ id: 'project-b', closed: true })
  assert.equal(projects.allExpanded, true)
})

test('groups project dialogues separately from standalone dialogues', () => {
  const rows = [
    row('project-a', 'project-1'),
    row('standalone-bound', '', { workspaceMode: 'bound' }),
    row('project-b', 'project-2'),
    row('standalone', ''),
  ]
  const projects = [{ id: 'project-1' }, { id: 'project-2' }, { id: 'empty-project' }]
  const grouped = groupConversationsForNavigation(rows, projects)
  assert.deepEqual(grouped.projects.map(({ project, items }) => [project.id, items.map(({ id }) => id)]), [
    ['project-1', ['project-a']],
    ['project-2', ['project-b']],
    ['empty-project', []],
  ])
  assert.deepEqual(grouped.dialogues.map(({ id }) => id), ['standalone-bound', 'standalone'])
})

test('startup waits for open projects and selects the first shared visible row', async () => {
  const rows = [
    row('closed', 'closed-project', { pinned: true, day: 9 }),
    row('unknown', 'unknown-project', { pinned: true, day: 8 }),
    row('recent', '', { day: 3, workspaceMode: 'bound' }),
    row('pinned', 'open-project', { pinned: true }),
    row('old'),
  ]
  const { conversations } = setup(rows, [])
  const ready = Promise.withResolvers()
  const requested = Promise.withResolvers()
  api.ProjectService.ListProjects = () => {
    requested.resolve()
    return ready.promise
  }
  const loading = conversations.loadConversations()
  await requested.promise
  assert.equal(conversations.activeId, null)
  ready.resolve([{ id: 'open-project', closed: false }, { id: 'closed-project', closed: true }])
  await loading
  assert.deepEqual(visibleIds(conversations), ['pinned', 'recent', 'old'])
  assert.equal(conversations.activeId, 'pinned')
  assert.equal(conversations.conversations.some(({ id }) => id === 'closed'), false)
})

test('explicit navigation while projects load keeps a hidden conversation selected', async () => {
  const { conversations } = setup([row('hidden', 'closed-project'), row('visible')], [])
  const ready = Promise.withResolvers()
  const requested = Promise.withResolvers()
  api.ProjectService.ListProjects = () => {
    requested.resolve()
    return ready.promise
  }
  const loading = conversations.loadConversations()
  await requested.promise
  await conversations.selectConversation('hidden')
  ready.resolve([])
  await loading
  assert.equal(conversations.activeId, 'hidden')
  assert.deepEqual(visibleIds(conversations), ['visible'])
})

test('closing the active project survives late refresh and deleting its active row chooses visible fallback', async () => {
  const rows = [row('active', 'open-project', { pinned: true }), row('fallback', '', { day: 2 })]
  const openProject = { id: 'open-project', closed: false }
  const { conversations, projects } = setup(rows, [openProject])
  await conversations.loadConversations()
  assert.equal(conversations.activeId, 'active')
  const staleProjectList = Promise.withResolvers()
  api.ProjectService.ListProjects = () => staleProjectList.promise
  api.ProjectService.CloseProject = async () => undefined
  const projectRefresh = projects.load()
  await projects.close(openProject.id)
  staleProjectList.resolve([openProject])
  await projectRefresh
  assert.equal(conversations.activeId, 'active')
  assert.deepEqual(visibleIds(conversations), ['fallback'])

  const staleConversationPage = Promise.withResolvers()
  const listConversationPage = api.ChatService.ListConversationPage
  api.ChatService.ListConversationPage = (request) => request.scope === 'project'
    ? staleConversationPage.promise
    : listConversationPage(request)
  api.ChatService.DeleteConversation = async () => undefined
  const conversationRefresh = conversations.refreshConversationGroup('project:open-project')
  await conversations.deleteConversation('active')
  staleConversationPage.resolve({ items: rows.filter((row) => row.projectId === 'open-project'), nextCursor: '', hasMore: false })
  await conversationRefresh
  assert.equal(conversations.activeId, 'fallback')
  assert.ok(conversations.conversations.every(({ id }) => id !== 'active'))
})

test('image-only messages send ordered attachment IDs to the selected model and return the receipt', async () => {
  const { conversations } = setup([row('media')], [])
  await conversations.loadConversations()
  const previousWindow = globalThis.window
  globalThis.window = { setTimeout() {} }
  const requests = []
  api.ChatService.SendWithAttachments = async input => {
    requests.push(input)
    return { runId: 'media-run', assistantMessageId: 'reply' }
  }
  try {
    const receipt = await conversations.send('', 'account::vision', 'standard', 'high', 'balanced', ['b','a'])
    assert.equal(receipt.runId, 'media-run')
    assert.deepEqual(requests, [{conversationId:'media', content:'', modelRef:'account::vision', presetId:'standard',
      reasoningEffort:'high', approvalMode:'balanced', attachmentIds:['b','a']}])
  } finally {
    if (previousWindow === undefined) delete globalThis.window
    else globalThis.window = previousWindow
  }
})

test('send recency, pin and conversation upsert survive list responses', async () => {
  const rows = [row('recent', '', { day: 2 }), row('send')]
  const { conversations } = setup(rows, [])
  await conversations.loadConversations()
  await conversations.selectConversation('send')
  api.ChatService.SendMessage = async () => ({ runId: 'run', assistantMessageId: 'assistant' })
  const previousWindow = globalThis.window
  globalThis.window = { setTimeout() {} }
  try {
    await conversations.send('hi', 'p::m')
  } finally {
    if (previousWindow === undefined) delete globalThis.window
    else globalThis.window = previousWindow
  }

  const staleConversationPage = Promise.withResolvers()
  api.ChatService.ListConversationPage = () => staleConversationPage.promise
  api.ChatService.SetConversationPinned = async () => undefined
  const refresh = conversations.refreshConversationGroup('dialogues')
  conversations.upsertConversation(row('new'))
  conversations.upsertConversation(row('new', '', { day: 3 }))
  const pin = conversations.togglePin('recent', true)
  await Promise.resolve()
  const updatedRecent = row('recent', '', { day: 4 })
  staleConversationPage.resolve({ items: [updatedRecent, row('send')], nextCursor: '', hasMore: false })
  await Promise.all([refresh, pin])
  assert.deepEqual(visibleIds(conversations), ['recent', 'send', 'new'])
  assert.equal(conversations.visibleConversations[0].updatedAt, updatedRecent.updatedAt)
})

function subscribe(conversations) {
  let handle
  api.Events.On = (_topic, listener) => {
    handle = listener
    return () => { handle = undefined }
  }
  conversations.startListening()
  return (conversationId, runId, seq, type, payload) => handle?.({
    data: { conversationId, runId, messageId: `message-${runId}`, seq, type, payload, timestamp: Date.now() },
  })
}

test('a title notification updates the original inactive row without overriding a manual rename', async () => {
  const { conversations } = setup([{ ...row('a'), title: '看图' }, { ...row('b'), title: '另一个' }], [])
  await conversations.loadConversations()
  await conversations.selectConversation('b')
  const emit = subscribe(conversations)
  api.ChatService.GetConversationTitle = async () => '销售图表分析'
  emit('a', 'r', 1, 'conversation_title_changed', {})
  await new Promise(resolve => setImmediate(resolve))
  assert.equal(conversations.conversations.find(c => c.id === 'a').title, '销售图表分析')
  assert.equal(conversations.activeId, 'b')
  const pending = Promise.withResolvers()
  api.ChatService.GetConversationTitle = () => pending.promise
  api.ChatService.RenameConversation = async () => undefined
  emit('a', 'r', 2, 'conversation_title_changed', {})
  await conversations.renameConversation('a', '手动保留')
  pending.resolve('销售图表分析')
  await new Promise(resolve => setImmediate(resolve))
  assert.equal(conversations.conversations.find(c => c.id === 'a').title, '手动保留')
})

test('event-only conversation details do not leak archived children into navigation', async () => {
  const { conversations } = setup([{ ...row('parent'), title: '父对话' }], [])
  api.ChatService.GetConversation = async (id) => id === 'child'
    ? { ...row('child'), title: '[子任务] 读取文件' }
    : { ...row('parent'), title: '父对话' }
  await conversations.loadConversations()
  await conversations.selectConversation('parent')
  const emit = subscribe(conversations)
  emit('child', 'child-run', 1, 'conversation_title_changed', {})
  await new Promise(resolve => setImmediate(resolve))
  assert.equal(conversations.conversations.some(({ id }) => id === 'child'), false)
  assert.deepEqual(visibleIds(conversations), ['parent'])
  conversations.stopListening()
})

test('subagent start hides an already cached child conversation from the sidebar', async () => {
  const { conversations } = setup([{ ...row('parent'), title: '父对话' }], [])
  await conversations.loadConversations()
  await conversations.selectConversation('parent')
  conversations.upsertConversation({ ...row('child'), title: '[子任务] 读取文件' })
  assert.equal(conversations.visibleConversations.some(({ id }) => id === 'child'), true)
  const emit = subscribe(conversations)
  emit('parent', 'parent-run', 1, 'subagent_start', {
    childRunId: 'child-run', childConversationId: 'child', brief: '读取文件',
  })
  assert.deepEqual(visibleIds(conversations), ['parent'])
  assert.equal(conversations.conversations.some(({ id }) => id === 'child'), false)
  conversations.stopListening()
})

test('subagent events remain scoped when the parent conversation is not active', async () => {
  const { conversations } = setup([{ ...row('parent'), title: '父对话' }, { ...row('other'), title: '其他对话' }], [])
  await conversations.loadConversations()
  await conversations.selectConversation('other')
  conversations.upsertConversation({ ...row('child'), title: '[子任务] 读取文件' })
  const emit = subscribe(conversations)
  emit('parent', 'parent-run', 1, 'subagent_start', {
    childRunId: 'child-run', childConversationId: 'child', brief: '读取文件',
  })
  emit('parent', 'parent-run', 2, 'subagent_end', {
    childRunId: 'child-run', childConversationId: 'child', brief: '读取文件', summary: '完成',
  })
  assert.equal(conversations.visibleConversations.some(({ id }) => id === 'child'), false)
  assert.equal(conversations.subagents['message-parent-run'][0].status, 'done')
  conversations.stopListening()
})

test('subagent detail selection keeps the parent scope and closes without navigating', async () => {
  const { conversations } = setup([{ ...row('parent'), title: '父对话' }], [])
  await conversations.loadConversations()
  const child = { childRunId: 'child-run', childConversationId: 'child', brief: '读取文件', status: 'done' }
  conversations.openSubagentDetail('parent', child)
  assert.equal(conversations.subagentDetail.parentConversationId, 'parent')
  assert.equal(conversations.subagentDetail.subagent.childRunId, 'child-run')
  assert.equal(conversations.activeId, 'parent')
  conversations.closeSubagentDetail()
  assert.equal(conversations.subagentDetail, null)
  assert.equal(conversations.activeId, 'parent')
})

test('run metrics received before send acknowledgement stay scoped across conversation and message reloads', async () => {
  const { conversations } = setup([row('chat-a'), row('chat-b')], [])
  await conversations.loadConversations()
  await conversations.selectConversation('chat-a')
  const emit = subscribe(conversations)
  const sent = Promise.withResolvers()
  const request = Promise.withResolvers()
  api.ChatService.SendMessage = () => {
    sent.resolve()
    return request.promise
  }
  const previousWindow = globalThis.window
  globalThis.window = { setTimeout() {} }
  try {
    const sending = conversations.send('hi', 'p::m')
    await sent.promise
    const running = { source: 'chat', startedAtMs: 1000, running: true, elapsedMs: 500, firstReplyMs: 50, totalTokens: 38 }
    emit('chat-a', 'run-a', 3, 'run_metrics', running)
    emit('chat-a', 'run-a', 2, 'run_metrics', { ...running, totalTokens: 1 })
    emit('chat-a', 'run-a', 3, 'run_metrics', { ...running, totalTokens: 1 })
    emit('chat-b', 'compare-run', 1, 'run_metrics', { ...running, source: 'compare' })
    assert.equal(conversations.getRunMetrics('chat-a', 'run-a').totalTokens, 38)
    await conversations.selectConversation('chat-b')
    assert.equal(conversations.getRunMetrics('chat-b', 'run-a'), null)
    assert.equal(conversations.getRunMetrics('chat-b', null), null)
    request.resolve({ runId: 'run-a', assistantMessageId: 'message-run-a' })
    await sending

    const final = { ...running, running: false, elapsedMs: 850, totalTokens: 41 }
    emit('chat-a', 'run-a', 4, 'run_metrics', final)
    emit('chat-a', 'run-a', 5, 'done', { status: 'done' })
    await conversations.selectConversation('chat-a')
    assert.deepEqual(conversations.getRunMetrics('chat-a', 'run-a'), final)
  } finally {
    conversations.stopListening()
    if (previousWindow === undefined) delete globalThis.window
    else globalThis.window = previousWindow
  }
})

test('the terminal event stops pending metrics without allowing late snapshots to restart the timer', () => {
  const { conversations } = setup([], [])
  const emit = subscribe(conversations)
  try {
    const running = { source: 'plan_implementation', startedAtMs: 1200, running: true, elapsedMs: 500 }
    emit('plan-chat', 'run-plan', 1, 'run_metrics', running)
    emit('plan-chat', 'run-plan', 4, 'done', { status: 'cancelled' })
    emit('plan-chat', 'run-plan', 2, 'run_metrics', { ...running, elapsedMs: 600 })
    assert.equal(conversations.getRunMetrics('plan-chat', null).running, false)
    assert.equal(conversations.getRunMetrics('plan-chat', null).elapsedMs, undefined)

    const final = { ...running, running: false, elapsedMs: 700 }
    emit('plan-chat', 'run-plan', 3, 'run_metrics', final)
    assert.deepEqual(conversations.getRunMetrics('plan-chat', 'run-plan'), final)
  } finally {
    conversations.stopListening()
  }
})

test('thinking text stays visible between frames and until the final message is loaded', async () => {
  const { conversations } = setup([row('thinking-chat')], [])
  await conversations.selectConversation('thinking-chat')
  const frames = []
  const previousRAF = globalThis.requestAnimationFrame
  globalThis.requestAnimationFrame = (callback) => frames.push(callback)
  let emit
  api.Events.On = (_, handler) => {
    emit = (type, seq, payload) => handler({
      conversationId: 'thinking-chat', messageId: 'thinking-message', runId: 'thinking-run', type, seq, payload,
    })
    return () => {}
  }
  const persisted = Promise.withResolvers()
  api.ChatService.ListMessages = () => persisted.promise
  conversations.startListening()
  try {
    emit('thinking', 1, { text: '第一段' })
    emit('thinking', 2, { text: '，第二段' })
    assert.equal(frames.length, 1)
    frames.shift()()
    assert.equal(conversations.thinking['thinking-message'].buffer, '第一段，第二段')

    emit('thinking', 3, { text: '，最后一段' })
    assert.equal(conversations.thinking['thinking-message'].buffer, '第一段，第二段')
    emit('done', 4, { status: 'done' })
    assert.equal(conversations.thinking['thinking-message'].buffer, '第一段，第二段，最后一段')
    emit('thinking', 2, { text: '，迟到的片段' })
    frames.shift()()
    assert.equal(conversations.thinking['thinking-message'].buffer, '第一段，第二段，最后一段')

    persisted.resolve([{
      id: 'thinking-message', runId: 'thinking-run', role: 'assistant', status: 'done',
      parts: [{ type: 'thinking', content: '第一段，第二段，最后一段' }],
    }])
    await persisted.promise
    assert.equal(conversations.thinking['thinking-message'], undefined)
    assert.equal(conversations.messages['thinking-chat'][0].parts[0].content, '第一段，第二段，最后一段')
  } finally {
    conversations.stopListening()
    if (previousRAF === undefined) delete globalThis.requestAnimationFrame
    else globalThis.requestAnimationFrame = previousRAF
  }
})

test('approval belongs to the conversation and stays independent of its Agent preset', async () => {
  const { conversations } = setup([row('agent-a'), row('agent-b')], [])
  await conversations.loadConversations()
  await conversations.selectConversation('agent-a')
  conversations.setApprovalMode('auto')
  api.ChatService.SetConversationPreset = async (...args) => {
    assert.deepEqual(args, ['agent-a', 'creator'])
  }
  await conversations.setConversationPreset('creator')
  assert.equal(conversations.conversations.find(({ id }) => id === 'agent-a').presetId, 'creator')
  assert.equal(conversations.activeApprovalMode, 'auto')

  await conversations.selectConversation('agent-b')
  assert.equal(conversations.activeApprovalMode, '')
  await conversations.selectConversation('agent-a')
  assert.equal(conversations.activeApprovalMode, 'auto')

  let explicitCalls = 0
  api.ChatService.SendMessageWithApproval = async (...args) => {
    explicitCalls++
    assert.deepEqual(args, ['agent-a', '检查现有工具', 'p::m', 'creator', '', 'auto'])
    return { runId: 'approval-run', assistantMessageId: 'approval-message' }
  }
  const previousWindow = globalThis.window
  globalThis.window = { setTimeout() {} }
  try {
    await conversations.send('检查现有工具', 'p::m', 'creator', '', conversations.activeApprovalMode)
  } finally {
    if (previousWindow === undefined) delete globalThis.window
    else globalThis.window = previousWindow
  }
  assert.equal(explicitCalls, 1)
  conversations.setApprovalMode('')
  assert.equal(conversations.activeApprovalMode, '')
})

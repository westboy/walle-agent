import { mkdir, writeFile } from 'node:fs/promises'
import { dirname, resolve } from 'node:path'

const options = {}
for (let index = 2; index < process.argv.length; index++) {
  const argument = process.argv[index]
  if (!argument.startsWith('--')) continue
  const raw = argument.slice(2)
  const separator = raw.indexOf('=')
  if (separator >= 0) {
    options[raw.slice(0, separator)] = raw.slice(separator + 1)
  } else {
    const value = process.argv[index + 1]
    if (value !== undefined && !value.startsWith('--')) {
      options[raw] = value
      index++
    } else {
      options[raw] = 'true'
    }
  }
}
const out = resolve(options.out ?? '.cache/frontend-memory-fixture.json')
const textChars = Number(options['text-chars'] ?? 2_380_000)
const blockCount = Number(options.blocks ?? 2_132)
const callCount = Number(options.calls ?? 2_189)
if (![textChars, blockCount, callCount].every(value => Number.isSafeInteger(value) && value > 0)) {
  throw new Error('text-chars, blocks and calls must be positive integers.')
}

const conversationId = 'memory-fixture-conversation'
const runId = 'memory-fixture-run'
const messageId = 'memory-fixture-message'
const pattern = 'walle 内存基线确定性正文。'
const textPartCount = Math.max(1, Math.ceil(blockCount / 4))
const toolPartCount = Math.max(1, blockCount - textPartCount)
const textPerPart = Math.ceil(textChars / textPartCount)
const callsPerToolPart = Math.floor(callCount / toolPartCount)
const extraCalls = callCount % toolPartCount
const parts = []
const messageParts = []
const toolOutputs = []
let writtenChars = 0
let ordinal = 0
let toolPartIndex = 0

function text(length) {
  let value = ''
  while (value.length < length) value += pattern
  return value.slice(0, length)
}

for (let block = 0; block < blockCount; block++) {
  const isText = block % 4 === 0
  if (isText) {
    const length = Math.min(textPerPart, textChars - writtenChars)
    if (length > 0) {
      const content = text(length)
      const id = `text-${block}`
      parts.push({ id, kind: 'text', text: content, thinking: block % 32 === 0 ? text(2_048) : '',
        ordinal: ordinal++, revision: 1, committedLength: content.length, sealed: true, breakBefore: false, calls: [] })
      messageParts.push({ seq: messageParts.length + 1, type: 'text', content })
      writtenChars += content.length
    }
    continue
  }
  const callsInBlock = callsPerToolPart + (toolPartIndex < extraCalls ? 1 : 0)
  const calls = Array.from({ length: callsInBlock }, (_, index) => ({
    id: `call-${block}-${index}`,
    tool: index % 2 ? 'shell_exec' : 'file_read',
    label: index % 2 ? '执行命令' : '读取文件',
    status: 'succeeded',
    reason: '',
    ordinal: index,
    revision: 1,
    started: true,
    durationMs: 10 + (block % 20),
  }))
  const id = `tools-${block}`
  parts.push({ id, kind: 'tools', text: '', thinking: '', ordinal: ordinal++, revision: 1,
    committedLength: 0, sealed: true, breakBefore: block > 0, calls })
  for (const call of calls) toolOutputs.push({ callId: call.id, output: text(4_096 + (block % 8) * 128) })
  toolPartIndex++
}

const fixture = {
  conversationId,
  message: {
    id: messageId,
    role: 'assistant',
    status: 'done',
    runId,
    createdAt: '2026-12-27T00:00:00Z',
    parts: messageParts,
    progress: { conversationId, runId, messageId, version: 1, revision: blockCount, finalized: true, parts },
  },
  toolOutputs,
  stats: { textChars: writtenChars, progressParts: parts.length, toolCalls: parts.reduce((total, part) => total + part.calls.length, 0), toolOutputs: toolOutputs.length },
}

await mkdir(dirname(out), { recursive: true })
await writeFile(out, JSON.stringify(fixture), 'utf8')
console.log(`Generated ${out}`)
console.log(JSON.stringify(fixture.stats))

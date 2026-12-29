export type CompanionStatus = 'idle' | 'thinking' | 'working' | 'waiting' | 'done' | 'error' | 'resting'
export type CompanionBubbleTone = 'neutral' | 'success' | 'warning' | 'danger'
export type CompanionSootheKind = 'long_task' | 'waiting' | 'failure' | 'fatigue' | 'crisis'

export const companionStatusCopy: Record<CompanionStatus, string> = {
  idle: '在呢。',
  thinking: '我想一下。',
  working: '正在处理。',
  waiting: '有个操作等你确认。',
  done: '搞定，结果在这。',
  error: '这次没成，打开看原因。',
  resting: '先歇会儿，进度我存着。',
}

export const companionSootheCopy: Record<CompanionSootheKind, string> = {
  long_task: '还在跑，我盯着，你先忙别的。',
  waiting: '有个操作等你确认，不急。',
  failure: '这次没成，打开看原因再决定。',
  fatigue: '先歇会儿，任务进度我存着。',
  crisis: '请立即联系当地急救或专业心理危机干预机构。',
}

const fatiguePattern = /累|疲惫|烦躁|焦虑|撑不住|想歇|歇一会/
const crisisPattern = /自杀|轻生|不想活|伤害自己|结束生命|离开这个世界/

export function companionInputSootheKind(text: string): CompanionSootheKind | null {
  if (crisisPattern.test(text)) return 'crisis'
  if (fatiguePattern.test(text)) return 'fatigue'
  return null
}

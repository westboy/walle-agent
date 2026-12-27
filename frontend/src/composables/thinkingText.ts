/** 统一思考记录的换行和行首空白，避免模型输出造成视觉参差。 */
export function normalizeThinkingText(text: string): string {
  return text.replace(/\r\n?/g, '\n').replace(/^[ \t]+/gm, '')
}

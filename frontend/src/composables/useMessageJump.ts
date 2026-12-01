import { ref } from 'vue'

const requestedMessageId = ref<string | null>(null)

function request(messageId: string) {
  requestedMessageId.value = messageId
}

function consume() {
  requestedMessageId.value = null
}

export function useMessageJump() {
  return { requestedMessageId, request, consume }
}

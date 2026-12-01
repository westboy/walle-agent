import { ref } from 'vue'

const requestedPath = ref<string | null>(null)

function request(path: string) {
  requestedPath.value = path
}

function consume() {
  requestedPath.value = null
}

export function useFilePreview() {
  return { requestedPath, request, consume }
}

type MemoryDiagnosticProvider = () => Record<string, unknown>

const providers = new Map<string, MemoryDiagnosticProvider>()

export interface WalleMemoryDiagnostics {
  capturedAt: number
  heapBytes?: { used: number; total: number; limit: number }
  dom: { nodes: number; messageRows: number; executionBlocks: number }
  stores: Record<string, Record<string, unknown>>
}

/** 诊断只接受调用方明确提供的计数与字节估算，禁止把消息正文或工具参数放入快照。 */
export function registerMemoryDiagnostics(name: string, provider: MemoryDiagnosticProvider): void {
  if (import.meta.env?.DEV !== true || providers.has(name)) return
  providers.set(name, provider)
}

export function readMemoryDiagnostics(): WalleMemoryDiagnostics {
  const stores: Record<string, Record<string, unknown>> = {}
  for (const [name, provider] of providers) {
    try {
      stores[name] = provider()
    } catch {
      stores[name] = { unavailable: true }
    }
  }
  const memory = (globalThis.performance as (Performance & {
    memory?: { usedJSHeapSize: number; totalJSHeapSize: number; jsHeapSizeLimit: number }
  }) | undefined)?.memory
  const doc = typeof document === 'undefined' ? undefined : document
  return {
    capturedAt: Date.now(),
    heapBytes: memory ? {
      used: memory.usedJSHeapSize,
      total: memory.totalJSHeapSize,
      limit: memory.jsHeapSizeLimit,
    } : undefined,
    dom: {
      nodes: doc?.querySelectorAll('*').length ?? 0,
      messageRows: doc?.querySelectorAll('.message-row').length ?? 0,
      executionBlocks: doc?.querySelectorAll('.execution-block').length ?? 0,
    },
    stores,
  }
}

/** 开发态提供只读快照，供 Windows 内存测量脚本和真机验收读取。 */
export function installMemoryDiagnostics(): void {
  if (import.meta.env?.DEV !== true || typeof window === 'undefined') return
  Object.defineProperty(window, '__WALLE_MEMORY__', {
    configurable: true,
    enumerable: false,
    get: () => readMemoryDiagnostics(),
  })
}

declare global {
  interface Window {
    readonly __WALLE_MEMORY__?: WalleMemoryDiagnostics
  }
}

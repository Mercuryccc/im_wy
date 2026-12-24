// @vitest-environment node
import { expect, it, vi } from 'vitest'

const h = vi.hoisted(() => ({ ports: [] as EventTarget[] }))
vi.mock('pdfjs-dist/legacy/build/pdf.worker.mjs?worker', () => ({
  default: class extends EventTarget {
    terminate = vi.fn()
    postMessage = vi.fn()
    constructor() {
      super()
      h.ports.push(this)
    }
  },
}))
vi.mock('pdfjs-dist/legacy/build/pdf.mjs', () => ({ PDFWorker: class { destroy = vi.fn() }, VerbosityLevel: { ERRORS: 0 } }))
const { startPdfWorker } = await import('../pdf-worker')

it('脚本没有加载到，和启动以后出错，分得开', () => {
  const [missing, error] = [vi.fn(), vi.fn()]
  startPdfWorker(missing, error)
  h.ports[0]!.dispatchEvent(new Event('error'))
  expect([missing.mock.calls.length, error.mock.calls.length]).toEqual([1, 0])
  startPdfWorker(missing, error)
  h.ports[1]!.dispatchEvent(new Event('message'))
  h.ports[1]!.dispatchEvent(new Event('error'))
  expect([missing.mock.calls.length, error.mock.calls.length]).toEqual([1, 1])
})

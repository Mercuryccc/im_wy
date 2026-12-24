// PDF.js 的解析放在 worker 里，和界面分开；脚本由本服务器提供
import { PDFWorker, VerbosityLevel } from 'pdfjs-dist/legacy/build/pdf.mjs'
import WorkerScript from 'pdfjs-dist/legacy/build/pdf.worker.mjs?worker'

/** onMissing：脚本没有加载到（启动后会先发一条消息，没收到过就是没加载到）；onError：运行中出错。 */
export function startPdfWorker(onMissing: () => void, onError: () => void): { worker: PDFWorker; stop: () => void } {
  const port = new WorkerScript()
  let started = false
  port.addEventListener('message', () => (started = true), { once: true })
  port.addEventListener('error', () => (started ? onError() : onMissing()))
  // 包里的类型把 port 写成了只能是 null
  const worker = new PDFWorker({ port: port as unknown as null, verbosity: VerbosityLevel.ERRORS })
  return {
    worker,
    stop() {
      worker.destroy()
      port.terminate()
    },
  }
}

// PDF.js 的解析放在 worker 里，和界面分开；脚本由本服务器提供
import { PDFWorker, VerbosityLevel } from 'pdfjs-dist/legacy/build/pdf.mjs'
import WorkerScript from 'pdfjs-dist/legacy/build/pdf.worker.mjs?worker'

/** onError：脚本没有加载到。 */
export function startPdfWorker(onError: () => void): { worker: PDFWorker; stop: () => void } {
  const port = new WorkerScript()
  port.addEventListener('error', onError)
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

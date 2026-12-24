/** 后台页面共用的时间和大小写法。时间按本机时区显示。 */

const two = (n: number): string => String(n).padStart(2, '0')

export const clockOf = (d: Date): string => `${two(d.getHours())}:${two(d.getMinutes())}`

/** 今天 08:57、昨天 18:22、12-15 08:20；不是今年的带年份。 */
export function shortTime(iso: string | null | undefined, now = new Date()): string {
  if (!iso) return '—'
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return '—'
  const day = (x: Date): number => new Date(x.getFullYear(), x.getMonth(), x.getDate()).getTime()
  const diff = Math.round((day(now) - day(d)) / 86_400_000)
  if (diff === 0) return `今天 ${clockOf(d)}`
  if (diff === 1) return `昨天 ${clockOf(d)}`
  const date = `${two(d.getMonth() + 1)}-${two(d.getDate())} ${clockOf(d)}`
  return d.getFullYear() === now.getFullYear() ? date : `${d.getFullYear()}-${date}`
}

/** 12-15 10:52：翻看记录时用，不写今天、昨天；不是今年的带年份。 */
export function dayTime(iso: string, now = new Date()): string {
  const full = fullTime(iso)
  return full.startsWith(`${now.getFullYear()}-`) ? full.slice(5) : full
}

/** 2026-12-14 09:05：详情里要看清年份的地方用。 */
export function fullTime(iso: string | null | undefined): string {
  if (!iso) return '—'
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return '—'
  return `${d.getFullYear()}-${two(d.getMonth() + 1)}-${two(d.getDate())} ${clockOf(d)}`
}

/** 2026-12-14 09:05:07：一条记录的详情里用。 */
export const exactTime = (iso: string): string => `${fullTime(iso)}:${two(new Date(iso).getSeconds())}`

/** 139****0021：列表里手机号中间四位不显示。 */
export const maskPhone = (phone: string): string => phone.replace(/^(\d{3})\d{4}(\d{4})$/, '$1****$2')

export function fileSize(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${Math.round(bytes / 1024)} KB`
  const gb = bytes / 1024 ** 3
  if (gb >= 1024) return `${Number((gb / 1024).toFixed(1))} TB`
  return gb >= 1 ? `${Number(gb.toFixed(1))} GB` : `${Number((bytes / 1024 ** 2).toFixed(1))} MB`
}

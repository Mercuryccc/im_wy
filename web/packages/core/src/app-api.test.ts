import { expect, it } from 'vitest'
import { AppApi } from './app-api'
import type { RestClient } from './rest'

it('按 ID 批量查应用和机器人：重复参数，每次各最多 100 个', async () => {
  const paths: string[] = []
  const rest = {
    get: (path: string) => {
      paths.push(path)
      return Promise.resolve({ apps: [{ id: paths.length }], robots: null })
    },
    resolveUrl: (path: string) => `https://im.local${path}`,
  } as unknown as RestClient
  const api = new AppApi(rest)
  expect(await api.lookup([5, 7], [12])).toEqual({ apps: [{ id: 1 }], robots: [] })
  expect(paths).toEqual(['/apps/lookup?app_ids=5&app_ids=7&robot_ids=12'])
  const many = Array.from({ length: 101 }, (_, i) => i + 1)
  expect((await api.lookup(many, [])).apps).toHaveLength(2)
  expect(paths[1]!.match(/app_ids=/g)).toHaveLength(100)
  expect(paths[2]).toBe('/apps/lookup?app_ids=101')
  expect(api.iconUrl({ icon_url: '/api/v1/apps/7/icon?v=1' })).toBe('https://im.local/api/v1/apps/7/icon?v=1')
  expect(api.iconUrl({})).toBeUndefined()
})

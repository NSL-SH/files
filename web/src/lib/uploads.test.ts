import type { PreviousUpload } from 'tus-js-client'
import { beforeEach, expect, test, vi } from 'vitest'
import { uploads } from './uploads.svelte'

// Stands in for the tus client: the uploads it has stored, and the URL each new
// upload was started with, null for one that starts from scratch.
const tus = vi.hoisted(() => ({
  find: async (): Promise<PreviousUpload[]> => [],
  started: [] as Array<string | null>,
}))

vi.mock('tus-js-client', () => ({
  Upload: class {
    url: string | null = null
    findPreviousUploads() {
      return tus.find()
    }
    // Like the real one, which continues at the stored URL.
    resumeFromPreviousUpload(previous: PreviousUpload) {
      this.url = previous.uploadUrl
    }
    start() {
      tus.started.push(this.url)
    }
  },
}))

function stored(uploadUrl: string, over: Partial<PreviousUpload> = {}): PreviousUpload {
  return {
    size: 1,
    metadata: { dest: '/Documents', relativePath: 'album/a.txt' },
    creationTime: '2026-01-01T10:00:00Z',
    urlStorageKey: uploadUrl,
    uploadUrl,
    parallelUploadUrls: null,
    ...over,
  }
}

/** Add album/a.txt to /Documents and return the URL its upload started with. */
async function add() {
  const before = tus.started.length
  uploads.add([{ file: new File(['x'], 'a.txt'), relativePath: 'album/a.txt' }], '/Documents')
  await vi.waitFor(() => expect(tus.started).toHaveLength(before + 1))
  return tus.started[before]
}

beforeEach(() => {
  for (const { id } of uploads.items) uploads.remove(id)
  tus.started.length = 0
})

test('resumes the stored upload of the same file and destination', async () => {
  tus.find = async () => [stored('/api/tus/1')]
  expect(await add()).toBe('/api/tus/1')
})

test.each([
  ['folder', { dest: '/Pictures', relativePath: 'album/a.txt' }],
  ['relative path', { dest: '/Documents', relativePath: 'other/a.txt' }],
])('starts afresh when the stored upload has another %s', async (_, metadata) => {
  tus.find = async () => [stored('/api/tus/1', { metadata })]
  expect(await add()).toBeNull()
})

test('resumes the newest of several matches', async () => {
  tus.find = async () => [
    stored('/api/tus/old', { creationTime: '2026-01-01T10:00:00Z' }),
    stored('/api/tus/new', { creationTime: '2026-01-03T10:00:00Z' }),
    stored('/api/tus/middle', { creationTime: '2026-01-02T10:00:00Z' }),
  ]
  expect(await add()).toBe('/api/tus/new')
})

test('does not attach two queued files to one stored upload', async () => {
  tus.find = async () => [stored('/api/tus/1')]
  expect(await add()).toBe('/api/tus/1')
  expect(await add()).toBeNull()
})

test('still uploads when the lookup fails', async () => {
  tus.find = async () => {
    throw new Error('storage unavailable')
  }
  expect(await add()).toBeNull()
})

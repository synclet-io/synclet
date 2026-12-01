import { describe, expect, it } from 'vitest'
import { formatBytes } from '../format'

describe('formatBytes', () => {
  it.each([
    [undefined, '-'],
    [0, '0 B'],
    [512, '512 B'],
    [1024, '1 KB'],
    [1536, '1.5 KB'],
    [20 * 1024 * 1024, '20 MB'],
    [150.4 * 1024 * 1024, '150 MB'],
    [1.25 * 1024 ** 3, '1.3 GB'],
    [5 * 1024 ** 6, '5120 PB'],
  ])('formats %s as %s', (bytes, expected) => {
    expect(formatBytes(bytes)).toBe(expected)
  })
})

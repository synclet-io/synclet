const numberSuffixes: [number, string][] = [
  [1e15, 'Q'],
  [1e12, 'T'],
  [1e9, 'B'],
  [1e6, 'M'],
  [1e3, 'K'],
]

/** Format a large number with compact suffix. "1.2M", "45.6K", "3B", or raw number if under 1000. */
export function formatNumber(n: number): string {
  for (const [threshold, suffix] of numberSuffixes) {
    if (n >= threshold) {
      const val = n / threshold
      return `${val % 1 === 0 ? val.toFixed(0) : val.toFixed(1)}${suffix}`
    }
  }
  return String(n)
}

/** Format duration in ms. "-" for undefined, "Xms" for sub-second, "X.Xs" for < 60s, "Xm Ys" for >= 60s. */
export function formatDuration(ms: number | undefined): string {
  if (ms == null || ms === 0)
    return '-'
  if (ms < 1000)
    return `${ms}ms`
  if (ms < 60000)
    return `${(ms / 1000).toFixed(1)}s`
  return `${Math.floor(ms / 60000)}m ${Math.round((ms % 60000) / 1000)}s`
}

const byteUnits = ['KB', 'MB', 'GB', 'TB', 'PB']

/** Format a byte count in binary units. "-" for undefined, "512 B", "1.5 KB", "20 MB". */
export function formatBytes(bytes: number | undefined): string {
  if (bytes == null)
    return '-'
  if (bytes < 1024)
    return `${bytes} B`

  let value = bytes / 1024
  let unit = 0
  while (value >= 1024 && unit < byteUnits.length - 1) {
    value /= 1024
    unit++
  }

  return `${value >= 100 || value % 1 === 0 ? value.toFixed(0) : value.toFixed(1)} ${byteUnits[unit]}`
}

/** Format a percentage with 1 decimal place. "98.5%" */
export function formatPercent(n: number): string {
  return `${n.toFixed(1)}%`
}

/** Format a Date as relative time. "2 minutes ago", "1 hour ago", "3 days ago". */
export function formatRelativeTime(date: Date): string {
  const now = new Date()
  const diffMs = now.getTime() - date.getTime()
  const diffSeconds = Math.floor(diffMs / 1000)
  const diffMinutes = Math.floor(diffSeconds / 60)
  const diffHours = Math.floor(diffMinutes / 60)
  const diffDays = Math.floor(diffHours / 24)

  if (diffDays > 0)
    return diffDays === 1 ? '1 day ago' : `${diffDays} days ago`
  if (diffHours > 0)
    return diffHours === 1 ? '1 hour ago' : `${diffHours} hours ago`
  if (diffMinutes > 0)
    return diffMinutes === 1 ? '1 minute ago' : `${diffMinutes} minutes ago`
  return 'just now'
}

/** Map a status string to a badge variant. */
export function statusVariant(status: string): 'success' | 'danger' | 'warning' | 'info' | 'gray' {
  const map: Record<string, 'success' | 'danger' | 'warning' | 'info' | 'gray'> = {
    active: 'success',
    completed: 'success',
    running: 'info',
    failed: 'danger',
    error: 'danger',
    scheduled: 'warning',
    starting: 'warning',
    paused: 'warning',
  }
  return map[status.toLowerCase()] || 'gray'
}

export type TrendDirection = 'up' | 'down' | 'flat'

/** Trend of a period-over-period delta. Text is "15.0% vs prev period" or "No change"; direction drives the arrow and colour. */
export function formatTrend(delta: number): { text: string, direction: TrendDirection } {
  if (delta === 0)
    return { text: 'No change', direction: 'flat' }
  return { text: `${Math.abs(delta).toFixed(1)}% vs prev period`, direction: delta > 0 ? 'up' : 'down' }
}

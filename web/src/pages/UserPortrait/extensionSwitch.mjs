// The API supplies one device report for an individual and a separate,
// already deduplicated device population for the overview.
const isCount = value => Number.isSafeInteger(value) && value >= 0
const label = hour => String(hour).padStart(2, '0') + ':00'

export function latestExtensionReport(portrait) {
  const { extensionSwitch: report, extensionSwitchUnavailable = false } = portrait ?? {}
  if (extensionSwitchUnavailable !== false) return { state: '无法确认' }
  if (report == null) return { state: '未上报' }
  const { enabled, receivedAt } = report
  // Date.parse accepts numeric strings and silently rolls invalid dates into March.
  if (typeof enabled !== 'boolean' || typeof receivedAt !== 'string' ||
    !/^\d{4}-\d{2}-\d{2}T(?:[01]\d|2[0-3]):[0-5]\d:[0-5]\d(?:\.\d{1,9})?(?:Z|[+-]\d{2}:\d{2})$/.test(receivedAt) ||
    !Number.isFinite(Date.parse(receivedAt))) return { state: '无法确认' }
  const day = receivedAt.slice(0, 10)
  if (new Date(day).toISOString().slice(0, 10) !== day) return { state: '无法确认' }
  return { state: enabled ? '已开启' : '已关闭', receivedAt }
}

export function extensionDeviceSummary(totals) {
  if (!totals || !isCount(totals.enabled) || !isCount(totals.disabled) ||
    (totals.unknown != null && !isCount(totals.unknown))) return null
  const counts = [
    { title: '已开启', value: totals.enabled },
    { title: '已关闭', value: totals.disabled },
  ]
  if (totals.unknown != null) counts.push({ title: '未上报', value: totals.unknown })
  return {
    counts,
    recent: totals.days === 30 ? openingHours(totals.hours) : null,
    all: openingHours(totals.allHours),
  }
}

// Each period comes independently deduplicated by device and hour.
// A missing all-time series must never be filled from the recent period.
function openingHours(hours) {
  if (!Array.isArray(hours) || hours.length !== 24) return null
  const values = Array(24)
  for (const row of hours) {
    if (!isCount(row?.hour) || row.hour > 23 || values[row.hour] !== undefined || !isCount(row.devices)) return null
    values[row.hour] = row.devices
  }
  const max = Math.max(...values)
  if (max === 0) return { empty: true }
  const peaks = values.flatMap((value, hour) => value === max ? [label(hour) + '–' + label(hour + 1)] : [])
  return { peaks, peakCount: max, series: { values, labels: values.map((_, hour) => label(hour)) } }
}

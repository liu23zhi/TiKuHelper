// Admin-only identity label. Keep the account ID next to the login name so
// administrators can still map a row to the numeric ID used by filters and
// support tickets. User-facing pages must show only the username.
export function formatAdminUserIdentity(username, userId) {
  const name = typeof username === 'string' ? username.trim() : String(username ?? '').trim()
  const id = Number(userId)
  if (name && Number.isSafeInteger(id) && id > 0) return `${name}（用户id：${id}）`
  if (name) return name
  if (Number.isSafeInteger(id) && id > 0) return `未知用户（用户id：${id}）`
  return '—'
}

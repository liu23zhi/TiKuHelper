export const CONSOLE_LIST_PAGE_SIZE = 20

export function readConsoleListPage(data, page, pageSize) {
  // During a rolling upgrade an older server can still answer with an array.
  // Even then, keep only the requested page in the table and in component state.
  if (Array.isArray(data)) {
    const offset = (page - 1) * pageSize
    return { items: data.slice(offset, offset + pageSize), hasNext: data.length > offset + pageSize }
  }
  if (!Array.isArray(data?.items) || typeof data.hasNext !== 'boolean' || data.items.length > pageSize
    || data.page !== page || data.pageSize !== pageSize) return null
  return { items: data.items, hasNext: data.hasNext }
}

import { isProductSoldOut } from './publicStock.ts'

interface PreviewProduct {
  id: number
  is_sold_out?: boolean
  stock_status?: string
}

interface PreviewPage<T> {
  products: T[]
  totalPages: number
}

export async function loadCategoryPreview<T extends PreviewProduct>(
  loadPage: (page: number) => Promise<PreviewPage<T>>,
  limit: number,
  isCurrent: () => boolean,
): Promise<T[]> {
  const available: T[] = []
  const soldOut: T[] = []
  const seen = new Set<number>()
  let totalPages = 1

  for (let page = 1; page <= totalPages && isCurrent(); page++) {
    const result = await loadPage(page)
    if (!isCurrent()) return []
    totalPages = result.totalPages
    if (result.products.length === 0) break

    for (const product of result.products) {
      if (seen.has(product.id)) continue
      seen.add(product.id)
      if (isProductSoldOut(product)) {
        if (soldOut.length < limit) soldOut.push(product)
      } else {
        available.push(product)
        if (available.length === limit) return available
      }
    }
  }

  return [...available, ...soldOut.slice(0, limit - available.length)]
}

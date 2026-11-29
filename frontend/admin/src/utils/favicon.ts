import { getImageUrl } from './image'
import defaultSiteIcon from '../assets/qshan-icon.png'

const SITE_ICON_LINK_ID = 'site-favicon'

export function resolveSiteIconHref(value: unknown): string {
  const icon = String(value || '').trim()
  return icon ? getImageUrl(icon) : defaultSiteIcon
}

export function applySiteIcon(value: unknown) {
  const link = document.getElementById(SITE_ICON_LINK_ID) as HTMLLinkElement | null
  if (link) {
    link.href = resolveSiteIconHref(value)
  }
}

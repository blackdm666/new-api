/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/

// 88API is served on several public domains (88api.ai for existing overseas
// customers, 88api.net since 88api.ai became unreachable from mainland China).
// One-click import links should point at the domain the console is opened on,
// so each customer keeps the address that works for them.
const PUBLIC_DOMAINS = ['88api.net', '88api.ai'] as const
const DEFAULT_DOMAIN = '88api.net'

export type PublicApiOrigins = {
  // https://api.<domain>, the dedicated API entry.
  api: string
  // https://<domain>, the site itself; also serves the API.
  site: string
}

export function resolvePublicDomain(hostname?: string): string {
  const host = (hostname ?? '').trim().toLowerCase().replace(/\.$/, '')
  for (const domain of PUBLIC_DOMAINS) {
    if (host === domain || host.endsWith(`.${domain}`)) return domain
  }
  return DEFAULT_DOMAIN
}

export function getPublicApiOrigins(hostname?: string): PublicApiOrigins {
  const host =
    hostname ??
    (typeof window !== 'undefined' ? window.location.hostname : undefined)
  const domain = resolvePublicDomain(host)
  return { api: `https://api.${domain}`, site: `https://${domain}` }
}

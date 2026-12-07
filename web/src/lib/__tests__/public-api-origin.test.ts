import { describe, expect, it } from 'vitest'

import {
  getPublicApiOrigins,
  resolvePublicDomain,
} from '../public-api-origin'

describe('public API origins', () => {
  it.each([
    ['88api.net', '88api.net'],
    ['api.88api.net', '88api.net'],
    ['88api.ai', '88api.ai'],
    ['us.88api.ai', '88api.ai'],
    ['API.88API.AI.', '88api.ai'],
    ['localhost', '88api.net'],
    ['evil88api.ai', '88api.net'],
    ['', '88api.net'],
  ])('maps %s to %s', (host, domain) => {
    expect(resolvePublicDomain(host)).toBe(domain)
  })

  it('builds api and site origins', () => {
    expect(getPublicApiOrigins('88api.ai')).toEqual({
      api: 'https://api.88api.ai',
      site: 'https://88api.ai',
    })
    expect(getPublicApiOrigins('88api.net')).toEqual({
      api: 'https://api.88api.net',
      site: 'https://88api.net',
    })
  })
})

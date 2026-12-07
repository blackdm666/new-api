import { describe, expect, it } from 'vitest'

import { buildGitHubOAuthUrl, githubRedirectUri } from '../oauth'

describe('GitHub OAuth redirect_uri', () => {
  it.each([
    ['https://88api.ai', 'https://88api.ai/oauth/github'],
    ['https://88api.net', 'https://88api.net/oauth/github'],
    ['https://88API.net', 'https://88api.net/oauth/github'],
    ['https://api.88api.net', undefined],
    ['https://evil88api.ai', undefined],
    ['http://88api.ai', undefined],
    ['http://localhost:5173', undefined],
    ['', undefined],
  ])('maps %s to %s', (origin, expected) => {
    expect(githubRedirectUri(origin)).toBe(expected)
  })

  it('adds redirect_uri on a site domain only', () => {
    expect(buildGitHubOAuthUrl('cid', 'st', 'https://88api.net')).toBe(
      'https://github.com/login/oauth/authorize?client_id=cid&state=st&scope=user:email&redirect_uri=https%3A%2F%2F88api.net%2Foauth%2Fgithub'
    )
    expect(buildGitHubOAuthUrl('cid', 'st', 'https://example.com')).toBe(
      'https://github.com/login/oauth/authorize?client_id=cid&state=st&scope=user:email'
    )
  })
})

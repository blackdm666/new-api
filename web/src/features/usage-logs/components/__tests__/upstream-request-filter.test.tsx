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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import { getCoreRowModel, useReactTable } from '@tanstack/react-table'
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { CommonLogsFilterBar } from '../common-logs-filter-bar'
import { UsageLogsProvider } from '../usage-logs-provider'

function FilterFixture() {
  const table = useReactTable({
    data: [],
    columns: [],
    getCoreRowModel: getCoreRowModel(),
  })
  return (
    <UsageLogsProvider>
      <CommonLogsFilterBar table={table} />
    </UsageLogsProvider>
  )
}

/** Opens the log filters of a page already searched by upstream request ID. */
async function renderSearchedFilter(role: number) {
  useAuthStore.getState().auth.setUser({ id: 1, username: 'viewer', role })
  vi.spyOn(window, 'scrollTo').mockImplementation(() => {})
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/group/') return { data: { success: true, data: [] } }
    if (url === '/api/user/self/groups') {
      return { data: { success: true, data: {} } }
    }
    return { data: { success: true, data: { quota: 0, rpm: 0, tpm: 0 } } }
  })
  const root = createRootRoute()
  const auth = createRoute({ getParentRoute: () => root, id: '_authenticated' })
  const logs = createRoute({
    getParentRoute: () => auth,
    path: '/usage-logs/$section',
    component: FilterFixture,
    validateSearch: (search: Record<string, unknown>) => search,
  })
  const router = createRouter({
    routeTree: root.addChildren([auth.addChildren([logs])]),
    history: createMemoryHistory({
      initialEntries: ['/usage-logs/common?upstreamRequestId=up-1'],
    }),
  })
  render(
    <QueryClientProvider
      client={
        new QueryClient({ defaultOptions: { queries: { retry: false } } })
      }
    >
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
  await userEvent.click(await screen.findByRole('button', { name: /Expand/ }))
  await waitFor(() => expect(statRequests()).not.toHaveLength(0))
}

function statRequests(): string[] {
  return vi
    .mocked(api.get)
    .mock.calls.map((call) => String(call[0]))
    .filter((url) => url.includes('/stat?'))
}

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  useAuthStore.getState().auth.setUser(null)
})

it('hides the upstream request ID search from a user and leaves it out of the request', async () => {
  await renderSearchedFilter(1)
  expect(screen.getByPlaceholderText('Request ID')).toBeVisible()
  expect(
    screen.queryByPlaceholderText('Upstream Request ID')
  ).not.toBeInTheDocument()
  for (const url of statRequests()) {
    expect(url).toContain('/api/log/self/stat?')
    expect(url).not.toContain('upstream_request_id')
  }
})

it('keeps the upstream request ID search for an administrator and sends it', async () => {
  await renderSearchedFilter(10)
  expect(screen.getByPlaceholderText('Upstream Request ID')).toHaveValue('up-1')
  for (const url of statRequests()) {
    expect(url).toContain('upstream_request_id=up-1')
  }
})

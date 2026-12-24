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
import assert from 'node:assert/strict'

import type { AxiosAdapter, InternalAxiosRequestConfig } from 'axios'
import { afterAll, describe, test } from 'vitest'

import { api } from '@/lib/api'

import { ignoreAffiliateTransfer, ignoreAffiliateUpgrade } from '../api'

describe('affiliate review ignore API', () => {
  const originalAdapter = api.defaults.adapter
  let captured: InternalAxiosRequestConfig | undefined
  const respond =
    (data: unknown): AxiosAdapter =>
    async (config) => {
      captured = config
      return { config, data, headers: {}, status: 200, statusText: 'OK' }
    }

  afterAll(() => {
    api.defaults.adapter = originalAdapter
  })

  test('ignores a balance transfer with the reviewer note', async () => {
    api.defaults.adapter = respond({ success: true, data: {} })

    await ignoreAffiliateTransfer(157, 'same browser as the invitee')

    assert.equal(captured?.url, '/api/affiliate/admin/transfers/157/ignore')
    assert.equal(captured?.method, 'post')
    assert.deepEqual(JSON.parse(String(captured?.data)), {
      reason: 'same browser as the invitee',
    })
  })

  test('ignores an upgrade for the reviewed target group only', async () => {
    api.defaults.adapter = respond({ success: true, data: {} })

    await ignoreAffiliateUpgrade(12093, '高级推广', '')

    assert.equal(
      captured?.url,
      '/api/affiliate/admin/upgrade-candidates/12093/ignore'
    )
    assert.equal(captured?.method, 'post')
    assert.deepEqual(JSON.parse(String(captured?.data)), {
      next_group: '高级推广',
      reason: '',
    })
  })

  test('surfaces the server reason when a transfer was already processed', async () => {
    api.defaults.adapter = respond({
      success: false,
      message: 'This balance transfer has already been processed',
    })

    await assert.rejects(
      ignoreAffiliateTransfer(157, ''),
      /already been processed/
    )
  })
})

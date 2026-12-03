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

import type { AxiosAdapter } from 'axios'
import { afterAll, describe, test } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore, type AuthBundle } from '@/stores/auth-store'

import {
  payAffiliatePayoutWithAlipay,
  refreshAffiliatePayoutAlipayStatus,
} from '../api'

describe('Alipay payout API error ownership', () => {
  const originalAdapter = api.defaults.adapter

  afterAll(() => {
    useAuthStore.getState().auth.reset('idle')
    api.defaults.adapter = originalAdapter
  })

  test('lets the payout screen own business-error toasts for pay and refresh actions', async () => {
    const skipBusinessErrorValues: Array<boolean | undefined> = []
    const proofHeaders: Array<unknown> = []
    const adapter: AxiosAdapter = async (config) => {
      skipBusinessErrorValues.push(config.skipBusinessError)
      proofHeaders.push(config.headers?.['X-Security-Proof'])
      return {
        config,
        data: { success: true, data: {} },
        headers: {},
        status: 200,
        statusText: 'OK',
      }
    }
    api.defaults.adapter = adapter
    // A proof-carrying request refreshes first unless the login is still fresh.
    useAuthStore.getState().auth.setBundle({
      access_token: 'access-token',
      token_type: 'Bearer',
      access_expires_at: Math.floor(Date.now() / 1000) + 600,
      user: { id: 1, username: 'root', role: 100 },
      session: {
        sid: 'session',
        current: true,
        login_method: 'password',
        ip: '127.0.0.1',
        user_agent: 'test',
        created_at: 1,
        last_active_at: 1,
      },
    } as AuthBundle)

    await payAffiliatePayoutWithAlipay(7, 'payout-proof')
    await refreshAffiliatePayoutAlipayStatus(7)

    assert.deepEqual(skipBusinessErrorValues, [true, true])
    // Only the payout itself carries the single-use settlement proof.
    assert.deepEqual(proofHeaders, ['payout-proof', undefined])
  })
})

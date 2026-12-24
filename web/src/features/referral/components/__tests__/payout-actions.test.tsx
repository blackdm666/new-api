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

import { describe, test } from 'vitest'

const { act } = await import('react')
const { createRoot } = await import('react-dom/client')
const { createInstance } = await import('i18next')
const { I18nextProvider, initReactI18next } = await import('react-i18next')
const { PayoutAdminRow } = await import('../../payouts-admin')
const { AFFILIATE_PAYOUT_STATUS } = await import('../../types')

const i18n = createInstance()
await i18n.use(initReactI18next).init({
  lng: 'en',
  resources: { en: { translation: {} } },
})

const reactTestGlobals = globalThis as typeof globalThis & {
  IS_REACT_ACT_ENVIRONMENT?: boolean
}
reactTestGlobals.IS_REACT_ACT_ENVIRONMENT = true

const basePayout = {
  id: 9,
  user_id: 3,
  request_id: 'payout-test',
  amount_cents: 10_000,
  amount_quota: 5_000_000,
  payment_method: 'alipay' as const,
  account_name: 'Recipient',
  account: 'recipient@example.com',
  account_last4: '.com',
  status: AFFILIATE_PAYOUT_STATUS.APPROVED,
  eligible_settlement_time: 1_786_291_200,
  created_time: 1_786_291_200,
  updated_time: 1_786_291_200,
  username: 'recipient-user',
  display_name: 'Recipient note',
  remark: 'Admin payout remark',
}

function findButton(container: HTMLElement, label: string): HTMLButtonElement {
  const button = [...container.querySelectorAll('button')].find((item) =>
    item.textContent?.includes(label)
  )
  assert.ok(button instanceof HTMLButtonElement)
  return button
}

function findMenuItem(label: string): HTMLElement {
  const item = [
    ...document.body.querySelectorAll<HTMLElement>('[role="menuitem"]'),
  ].find((element) => element.textContent?.includes(label))
  assert.ok(item)
  return item
}

async function openPayoutMenu(container: HTMLElement) {
  await act(async () => {
    findButton(container, 'Settle payout').click()
    await Promise.resolve()
  })
}

describe('administrator payout actions', () => {
  test('groups manual and Alipay actions in one compact settlement menu', async () => {
    const actions: string[] = []
    const container = document.createElement('div')
    document.body.append(container)
    const root = createRoot(container)
    await act(async () => {
      root.render(
        <I18nextProvider i18n={i18n}>
          <table>
            <tbody>
              <PayoutAdminRow
                item={basePayout}
                directPayoutAvailable
                refreshing={false}
                rescoring={false}
                rescoreDisabled={false}
                onRescore={() => {}}
                onAction={(action) => actions.push(action)}
                onRefresh={() => {}}
              />
            </tbody>
          </table>
        </I18nextProvider>
      )
    })

    // user information, settle payout and re-score
    assert.equal(container.querySelectorAll('button').length, 3)
    assert.ok(
      container.querySelector(
        'button[aria-label="User Information: recipient-user"]'
      )
    )
    assert.match(
      container.textContent ?? '',
      /recipient-userRemark: Admin payout remarkUID 3/
    )
    assert.doesNotMatch(container.textContent ?? '', /Recipient note/)
    assert.match(
      findButton(container, 'Settle payout').textContent ?? '',
      /Settle payout/
    )

    await openPayoutMenu(container)
    await act(async () => findMenuItem('Manual payout').click())
    await openPayoutMenu(container)
    await act(async () => findMenuItem('Alipay direct payout').click())
    await openPayoutMenu(container)
    await act(async () => findMenuItem('Close without payout').click())
    assert.deepEqual(actions, ['manual', 'alipay', 'close'])
    assert.doesNotMatch(container.textContent ?? '', /Payment reference/)
    await act(async () => root.unmount())
    container.remove()
  })

  test('keeps manual payout available when direct credentials are unavailable', async () => {
    const container = document.createElement('div')
    document.body.append(container)
    const root = createRoot(container)
    await act(async () => {
      root.render(
        <I18nextProvider i18n={i18n}>
          <table>
            <tbody>
              <PayoutAdminRow
                item={basePayout}
                directPayoutAvailable={false}
                refreshing={false}
                rescoring={false}
                rescoreDisabled={false}
                onRescore={() => {}}
                onAction={() => {}}
                onRefresh={() => {}}
              />
            </tbody>
          </table>
        </I18nextProvider>
      )
    })

    assert.equal(findButton(container, 'Settle payout').disabled, false)
    await openPayoutMenu(container)
    assert.equal(
      findMenuItem('Manual payout').getAttribute('aria-disabled'),
      null
    )
    assert.equal(
      findMenuItem('Alipay direct payout').getAttribute('aria-disabled'),
      'true'
    )
    await act(async () => root.unmount())
    container.remove()
  })

  test('stacks provider failures below the status and keeps payout actions on one line', async () => {
    const providerError =
      'The payout provider rejected this transfer with a deliberately long diagnostic message'
    const container = document.createElement('div')
    document.body.append(container)
    const root = createRoot(container)
    await act(async () => {
      root.render(
        <I18nextProvider i18n={i18n}>
          <table>
            <tbody>
              <PayoutAdminRow
                item={{
                  ...basePayout,
                  provider_error_code: 'PROVIDER_REJECTED',
                  provider_error_message: providerError,
                }}
                directPayoutAvailable
                refreshing={false}
                rescoring={false}
                rescoreDisabled={false}
                onRescore={() => {}}
                onAction={() => {}}
                onRefresh={() => {}}
              />
            </tbody>
          </table>
        </I18nextProvider>
      )
    })

    const errorText = [...container.querySelectorAll('span')].find(
      (element) => element.textContent === providerError
    )
    assert.ok(errorText)
    assert.equal(errorText.parentElement?.classList.contains('flex-col'), true)

    const settlementButton = findButton(container, 'Settle payout')
    assert.equal(
      settlementButton.closest('td')?.classList.contains('min-w-[150px]'),
      true
    )
    assert.equal(
      settlementButton.closest('td')?.classList.contains('align-middle'),
      true
    )
    assert.equal(
      errorText.closest('td')?.classList.contains('align-middle'),
      true
    )
    assert.equal(
      settlementButton.closest('td')?.classList.contains('whitespace-nowrap'),
      true
    )

    await act(async () => root.unmount())
    container.remove()
  })

  test('only permits status refresh while an Alipay payout is processing', async () => {
    let refreshes = 0
    const container = document.createElement('div')
    document.body.append(container)
    const root = createRoot(container)
    await act(async () => {
      root.render(
        <I18nextProvider i18n={i18n}>
          <table>
            <tbody>
              <PayoutAdminRow
                item={{
                  ...basePayout,
                  status: AFFILIATE_PAYOUT_STATUS.PROCESSING,
                  disbursement_mode: 'alipay_direct',
                }}
                directPayoutAvailable
                refreshing={false}
                rescoring={false}
                rescoreDisabled={false}
                onRescore={() => {}}
                onAction={() => {}}
                onRefresh={() => {
                  refreshes += 1
                }}
              />
            </tbody>
          </table>
        </I18nextProvider>
      )
    })

    await act(async () =>
      findButton(container, 'Refresh payout status').click()
    )
    assert.equal(refreshes, 1)
    assert.equal(
      [...container.querySelectorAll('button')].some((button) =>
        button.textContent?.includes('Settle payout')
      ),
      false
    )
    await act(async () => root.unmount())
    container.remove()
  })

  test('keeps rejection reasons user-facing and localizes signature diagnostics for administrators', async () => {
    const container = document.createElement('div')
    document.body.append(container)
    const root = createRoot(container)
    await act(async () => {
      root.render(
        <I18nextProvider i18n={i18n}>
          <table>
            <tbody>
              <PayoutAdminRow
                item={{
                  ...basePayout,
                  status: AFFILIATE_PAYOUT_STATUS.REJECTED,
                  reject_reason: 'Reason intended for the user',
                  provider_error_code: 'RESPONSE_SIGNATURE_VERIFICATION_FAILED',
                  provider_error_message:
                    'response signature verification failed',
                }}
                directPayoutAvailable
                refreshing={false}
                rescoring={false}
                rescoreDisabled={false}
                onRescore={() => {}}
                onAction={() => {}}
                onRefresh={() => {}}
              />
            </tbody>
          </table>
        </I18nextProvider>
      )
    })

    assert.doesNotMatch(
      container.textContent ?? '',
      /Reason intended for the user/
    )
    assert.match(
      container.textContent ?? '',
      /Alipay response verification failed/
    )
    await act(async () => root.unmount())
    container.remove()
  })

  test('offers closing without payout beside review actions for a pending application', async () => {
    const actions: string[] = []
    const container = document.createElement('div')
    document.body.append(container)
    const root = createRoot(container)
    await act(async () => {
      root.render(
        <I18nextProvider i18n={i18n}>
          <table>
            <tbody>
              <PayoutAdminRow
                item={{
                  ...basePayout,
                  status: AFFILIATE_PAYOUT_STATUS.PENDING,
                }}
                directPayoutAvailable
                refreshing={false}
                rescoring={false}
                rescoreDisabled={false}
                onRescore={() => {}}
                onAction={(action) => actions.push(action)}
                onRefresh={() => {}}
              />
            </tbody>
          </table>
        </I18nextProvider>
      )
    })

    const closeButton = container.querySelector<HTMLButtonElement>(
      'button[aria-label="Close without payout"]'
    )
    assert.ok(closeButton)
    await act(async () => closeButton.click())
    assert.deepEqual(actions, ['close'])
    await act(async () => root.unmount())
    container.remove()
  })

  test('shows closed applications without any settlement action', async () => {
    const container = document.createElement('div')
    document.body.append(container)
    const root = createRoot(container)
    await act(async () => {
      root.render(
        <I18nextProvider i18n={i18n}>
          <table>
            <tbody>
              <PayoutAdminRow
                item={{ ...basePayout, status: AFFILIATE_PAYOUT_STATUS.CLOSED }}
                directPayoutAvailable
                refreshing={false}
                rescoring={false}
                rescoreDisabled={false}
                onRescore={() => {}}
                onAction={() => {}}
                onRefresh={() => {}}
              />
            </tbody>
          </table>
        </I18nextProvider>
      )
    })

    assert.match(container.textContent ?? '', /Closed without payout/)
    assert.doesNotMatch(container.textContent ?? '', /Settle payout/)
    await act(async () => root.unmount())
    container.remove()
  })

  test('shows the requester score with its evidence and re-scores on click', async () => {
    let rescored = 0
    const container = document.createElement('div')
    document.body.append(container)
    const root = createRoot(container)
    await act(async () => {
      root.render(
        <I18nextProvider i18n={i18n}>
          <table>
            <tbody>
              <PayoutAdminRow
                item={{
                  ...basePayout,
                  status: AFFILIATE_PAYOUT_STATUS.PENDING,
                  risk_score: 7,
                  risk_evaluated_time: 1_792_900_010,
                  risk: {
                    invitee_count: 1,
                    single_invitee: true,
                    invitee_cluster_count: 0,
                    suspicious_commission_cents: 10_000,
                    total_commission_cents: 10_000,
                    pairs: [
                      {
                        invitee_id: 30_470,
                        invitee_username: 'alt-account',
                        score: 6,
                        signals: ['shared_ip', 'same_user_agent'],
                        shared_ip: '203.0.113.7',
                        registration_gap_seconds: 2160,
                        commission_cents: 10_000,
                      },
                    ],
                  },
                }}
                directPayoutAvailable
                refreshing={false}
                rescoring={false}
                rescoreDisabled={false}
                onAction={() => {}}
                onRefresh={() => {}}
                onRescore={() => {
                  rescored += 1
                }}
              />
            </tbody>
          </table>
        </I18nextProvider>
      )
    })

    const text = container.textContent ?? ''
    assert.match(text, /7High risk/)
    assert.match(text, /alt-account#30470\+6/)
    assert.match(text, /Shared rare IP 203\.0\.113\.7/)
    assert.match(text, /\(100%\)/)
    const rescore = container.querySelector<HTMLButtonElement>(
      'button[aria-label="Re-score"]'
    )
    assert.ok(rescore)
    await act(async () => rescore.click())
    assert.equal(rescored, 1)
    await act(async () => root.unmount())
    container.remove()
  })

  test('marks a requester without a stored score as not scored', async () => {
    const container = document.createElement('div')
    document.body.append(container)
    const root = createRoot(container)
    await act(async () => {
      root.render(
        <I18nextProvider i18n={i18n}>
          <table>
            <tbody>
              <PayoutAdminRow
                item={basePayout}
                directPayoutAvailable
                refreshing={false}
                rescoring={false}
                rescoreDisabled={false}
                onAction={() => {}}
                onRefresh={() => {}}
                onRescore={() => {}}
              />
            </tbody>
          </table>
        </I18nextProvider>
      )
    })
    assert.match(container.textContent ?? '', /Not scored/)
    await act(async () => root.unmount())
    container.remove()
  })
})

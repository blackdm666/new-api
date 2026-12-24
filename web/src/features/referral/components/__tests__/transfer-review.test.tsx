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
const { TransferReviewActions } = await import('../../transfer-review-admin')
const { affiliateRiskLevel } = await import('../../lib')

const i18n = createInstance()
await i18n.use(initReactI18next).init({
  lng: 'en',
  resources: { en: { translation: {} } },
})

const reactTestGlobals = globalThis as typeof globalThis & {
  IS_REACT_ACT_ENVIRONMENT?: boolean
}
reactTestGlobals.IS_REACT_ACT_ENVIRONMENT = true

describe('balance transfer review', () => {
  test('maps the agreed score thresholds to risk levels', () => {
    assert.equal(affiliateRiskLevel(5), 'high')
    assert.equal(affiliateRiskLevel(4), 'medium')
    assert.equal(affiliateRiskLevel(3), 'medium')
    assert.equal(affiliateRiskLevel(2), 'low')
  })

  test('offers approve, reject and ignore, and reports the chosen decision', async () => {
    const actions: string[] = []
    let rescored = 0
    const container = document.createElement('div')
    document.body.append(container)
    const root = createRoot(container)
    await act(async () => {
      root.render(
        <I18nextProvider i18n={i18n}>
          <TransferReviewActions
            rescoring={false}
            rescoreDisabled={false}
            onAction={(action) => actions.push(action)}
            onRescore={() => {
              rescored += 1
            }}
          />
        </I18nextProvider>
      )
    })
    const button = (label: string) => {
      const found = [...container.querySelectorAll('button')].find(
        (item) =>
          item.textContent === label ||
          item.getAttribute('aria-label') === label
      )
      assert.ok(found instanceof HTMLButtonElement, label)
      return found
    }

    await act(async () => button('Ignore').click())
    await act(async () => button('Reject').click())
    await act(async () => button('Approve').click())
    await act(async () => button('Re-score').click())

    assert.deepEqual(actions, ['ignore', 'reject', 'approve'])
    assert.equal(rescored, 1)
    await act(async () => root.unmount())
    container.remove()
  })

  test('disables only re-scoring while another row is being re-scored', async () => {
    const container = document.createElement('div')
    document.body.append(container)
    const root = createRoot(container)
    await act(async () => {
      root.render(
        <I18nextProvider i18n={i18n}>
          <TransferReviewActions
            rescoring={false}
            rescoreDisabled
            onAction={() => {}}
            onRescore={() => {}}
          />
        </I18nextProvider>
      )
    })
    const disabled = [...container.querySelectorAll('button')]
      .filter((item) => item.disabled)
      .map((item) => item.getAttribute('aria-label'))
    assert.deepEqual(disabled, ['Re-score'])
    await act(async () => root.unmount())
    container.remove()
  })
})

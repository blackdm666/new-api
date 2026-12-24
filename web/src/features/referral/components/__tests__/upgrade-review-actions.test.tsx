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
const { TopInviteeShare, UpgradeReviewActions } =
  await import('../../upgrade-review-actions')

const i18n = createInstance()
await i18n.use(initReactI18next).init({
  lng: 'en',
  resources: { en: { translation: {} } },
})

const reactTestGlobals = globalThis as typeof globalThis & {
  IS_REACT_ACT_ENVIRONMENT?: boolean
}
reactTestGlobals.IS_REACT_ACT_ENVIRONMENT = true

async function renderActions(props: {
  upgrading: boolean
  disabled: boolean
  onApprove: () => void
  onIgnore: () => void
}) {
  const container = document.createElement('div')
  document.body.append(container)
  const root = createRoot(container)
  await act(async () => {
    root.render(
      <I18nextProvider i18n={i18n}>
        <UpgradeReviewActions {...props} />
      </I18nextProvider>
    )
  })
  return {
    buttons: [...container.querySelectorAll('button')],
    cleanup: async () => {
      await act(async () => root.unmount())
      container.remove()
    },
  }
}

describe('promoter upgrade review actions', () => {
  test('lets the reviewer upgrade the promoter or set them aside', async () => {
    const calls: string[] = []
    const rendered = await renderActions({
      upgrading: false,
      disabled: false,
      onApprove: () => calls.push('approve'),
      onIgnore: () => calls.push('ignore'),
    })
    assert.deepEqual(
      rendered.buttons.map((item) => item.textContent),
      ['Approve upgrade', 'Ignore']
    )

    await act(async () => rendered.buttons[1].click())
    await act(async () => rendered.buttons[0].click())

    assert.deepEqual(calls, ['ignore', 'approve'])
    await rendered.cleanup()
  })

  test('blocks both decisions while an upgrade is being saved', async () => {
    const calls: string[] = []
    const rendered = await renderActions({
      upgrading: true,
      disabled: true,
      onApprove: () => calls.push('approve'),
      onIgnore: () => calls.push('ignore'),
    })
    assert.equal(rendered.buttons[0].textContent, 'Upgrading')
    assert.ok(rendered.buttons.every((item) => item.disabled))

    await act(async () => rendered.buttons[1].click())

    assert.deepEqual(calls, [])
    await rendered.cleanup()
  })

  test('shows how much of the top-up amount the largest invitee carries', async () => {
    const candidate = {
      inviter_id: 12093,
      username: 'solo',
      display_name: '',
      current_group: 'default',
      effective_invitee_count: 1,
      threshold: 50,
      effective_top_up_amount_cents: 342_600,
      top_up_amount_threshold_cents: 200_000,
      eligible_by_invitees: false,
      eligible_by_top_up_amount: true,
      next_group: 'advanced',
      next_rate_basis_points: 1000,
    }
    const render = async (topInviteeCents?: number) => {
      const container = document.createElement('div')
      document.body.append(container)
      const root = createRoot(container)
      await act(async () => {
        root.render(
          <I18nextProvider i18n={i18n}>
            <TopInviteeShare
              item={{
                ...candidate,
                top_invitee_top_up_amount_cents: topInviteeCents,
              }}
            />
          </I18nextProvider>
        )
      })
      const text = container.textContent ?? ''
      await act(async () => root.unmount())
      container.remove()
      return text
    }

    assert.match(
      await render(342_600),
      /Largest invitee: 100% of the top-up amount/
    )
    assert.match(
      await render(85_650),
      /Largest invitee: 25% of the top-up amount/
    )
    // Older servers do not send the figure.
    assert.equal(await render(undefined), '')
  })
})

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

import type { AffiliateRiskSubject } from '../../risk-evidence'
import type { AffiliateRiskDetail } from '../../types'

const { act } = await import('react')
const { createRoot } = await import('react-dom/client')
const { createInstance } = await import('i18next')
const { I18nextProvider, initReactI18next } = await import('react-i18next')
const { AffiliateRescoreButton, AffiliateRiskBadge, AffiliateRiskEvidence } =
  await import('../../risk-evidence')

const i18n = createInstance()
await i18n.use(initReactI18next).init({
  lng: 'en',
  resources: { en: { translation: {} } },
})

const reactTestGlobals = globalThis as typeof globalThis & {
  IS_REACT_ACT_ENVIRONMENT?: boolean
}
reactTestGlobals.IS_REACT_ACT_ENVIRONMENT = true

const scoredRisk: AffiliateRiskDetail = {
  invitee_count: 1,
  single_invitee: true,
  invitee_cluster_count: 0,
  suspicious_commission_cents: 495,
  pairs: [
    {
      invitee_id: 7343,
      invitee_username: 'esun',
      score: 9,
      signals: [
        'shared_ip',
        'same_user_agent',
        'registered_within_day',
        'similar_name',
      ],
      shared_ip: '101.68.113.42',
      registration_gap_seconds: 360,
      commission_cents: 495,
    },
  ],
}

const scored: AffiliateRiskSubject = {
  risk_score: 10,
  risk_evaluated_time: 1_792_900_010,
  risk: scoredRisk,
}

async function renderInto(node: React.ReactNode) {
  const container = document.createElement('div')
  document.body.append(container)
  const root = createRoot(container)
  await act(async () => {
    root.render(<I18nextProvider i18n={i18n}>{node}</I18nextProvider>)
  })
  return {
    container,
    text: container.textContent ?? '',
    cleanup: async () => {
      await act(async () => root.unmount())
      container.remove()
    },
  }
}

describe('self-referral score', () => {
  test('shows a scoring placeholder for a transfer whose score is on its way', async () => {
    const rendered = await renderInto(<AffiliateRiskBadge item={{}} scoring />)
    assert.match(rendered.text, /Scoring/)
    await rendered.cleanup()
  })

  test('says a promoter has not been scored when no score is stored', async () => {
    const rendered = await renderInto(<AffiliateRiskBadge item={{}} />)
    assert.match(rendered.text, /Not scored/)
    await rendered.cleanup()
  })

  test('shows the score, invitee and every signal behind it', async () => {
    const badge = await renderInto(<AffiliateRiskBadge item={scored} />)
    assert.match(badge.text, /10High risk/)
    await badge.cleanup()

    const evidence = await renderInto(<AffiliateRiskEvidence item={scored} />)
    assert.match(evidence.text, /Only one paying invitee/)
    assert.match(evidence.text, /Suspicious commission/)
    assert.doesNotMatch(evidence.text, /%\)/)
    assert.match(evidence.text, /esun#7343\+9/)
    assert.match(evidence.text, /Shared rare IP 101\.68\.113\.42/)
    assert.doesNotMatch(evidence.text, /recorded/)
    assert.match(evidence.text, /Same browser/)
    assert.match(evidence.text, /Registered 6 min apart/)
    assert.match(evidence.text, /Similar username or email/)
    await evidence.cleanup()
  })

  test('shows the suspicious share of all commission when the total is known', async () => {
    const evidence = await renderInto(
      <AffiliateRiskEvidence
        item={{
          ...scored,
          risk: {
            ...scoredRisk,
            invitee_count: 4,
            single_invitee: false,
            total_commission_cents: 1980,
          },
        }}
      />
    )
    assert.match(evidence.text, /4 paying invitees/)
    assert.match(evidence.text, /Suspicious commission .* of .* \(25%\)/)
    await evidence.cleanup()
  })

  test('says when a kept shared IP was first recorded', async () => {
    const pair = scoredRisk.pairs[0]
    const evidence = await renderInto(
      <AffiliateRiskEvidence
        item={{
          ...scored,
          risk: {
            ...scoredRisk,
            pairs: [{ ...pair, evidence_time: 1_792_000_000 }],
          },
        }}
      />
    )
    assert.match(
      evidence.text,
      /Shared rare IP 101\.68\.113\.42 \(recorded \d{4}-\d{2}-\d{2} /
    )
    await evidence.cleanup()
  })

  test('re-scores on click and stays disabled while another promoter is being scored', async () => {
    let rescored = 0
    const idle = await renderInto(
      <AffiliateRescoreButton
        rescoring={false}
        disabled={false}
        onRescore={() => {
          rescored += 1
        }}
      />
    )
    const button = idle.container.querySelector<HTMLButtonElement>(
      'button[aria-label="Re-score"]'
    )
    assert.ok(button)
    await act(async () => button.click())
    assert.equal(rescored, 1)
    await idle.cleanup()

    const busy = await renderInto(
      <AffiliateRescoreButton
        rescoring={false}
        disabled
        onRescore={() => {
          rescored += 1
        }}
      />
    )
    assert.equal(
      busy.container.querySelector<HTMLButtonElement>(
        'button[aria-label="Re-score"]'
      )?.disabled,
      true
    )
    await busy.cleanup()
  })
})

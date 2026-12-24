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
import { RefreshCw } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { formatTimestampToDate } from '@/lib/format'
import { cn } from '@/lib/utils'

import {
  AFFILIATE_RISK_LEVEL_META,
  AFFILIATE_RISK_SIGNAL_LABEL_KEYS,
  affiliateRiskLevel,
  formatCents,
} from './lib'
import type { AffiliateRiskDetail, AffiliateRiskPair } from './types'

const SHOWN_PAIRS = 3

/**
 * The self-referral score a reviewed record carries about its requester:
 * a balance transfer, a payout or a tier upgrade.
 */
export type AffiliateRiskSubject = {
  risk_score?: number
  risk_evaluated_time?: number
  risk?: AffiliateRiskDetail
}

/**
 * Score badge. A balance transfer is scored right after it is submitted, so
 * a missing score means it is on its way (`scoring`); a promoter who never
 * asked for money has simply not been scored.
 */
export function AffiliateRiskBadge(props: {
  item: AffiliateRiskSubject
  scoring?: boolean
}) {
  const { t } = useTranslation()
  if (!props.item.risk_evaluated_time) {
    return (
      <span className='text-muted-foreground text-xs'>
        {props.scoring ? t('Scoring') : t('Not scored')}
      </span>
    )
  }
  const score = props.item.risk_score ?? 0
  const meta = AFFILIATE_RISK_LEVEL_META[affiliateRiskLevel(score)]
  return (
    <Badge variant='outline' className={cn('font-normal', meta.className)}>
      <span className='font-semibold tabular-nums'>{score}</span>
      {t(meta.labelKey)}
    </Badge>
  )
}

export function AffiliateRiskEvidence(props: { item: AffiliateRiskSubject }) {
  const { t } = useTranslation()
  const risk = props.item.risk
  if (!risk) return <span className='text-muted-foreground text-xs'>—</span>
  const notes: string[] = [
    risk.single_invitee
      ? t('Only one paying invitee')
      : t('{{n}} paying invitees', { n: risk.invitee_count }),
  ]
  if (risk.invitee_cluster_count > 0) {
    notes.push(
      t('{{n}} groups of invitees share IPs', {
        n: risk.invitee_cluster_count,
      })
    )
  }
  if (risk.suspicious_commission_cents > 0) {
    const amount = formatCents(risk.suspicious_commission_cents)
    const total = risk.total_commission_cents ?? 0
    notes.push(
      total > 0
        ? t('Suspicious commission {{amount}} of {{total}} ({{percent}}%)', {
            amount,
            total: formatCents(total),
            percent: Math.round(
              (risk.suspicious_commission_cents / total) * 100
            ),
          })
        : t('Suspicious commission {{amount}}', { amount })
    )
  }
  return (
    <div className='space-y-1.5 text-xs'>
      <p className='text-muted-foreground'>{notes.join(' · ')}</p>
      {risk.pairs.slice(0, SHOWN_PAIRS).map((pair) => (
        <RiskPairLine key={pair.invitee_id} pair={pair} />
      ))}
      {risk.pairs.length > SHOWN_PAIRS ? (
        <p className='text-muted-foreground'>
          {t('{{n}} more invitees with signals', {
            n: risk.pairs.length - SHOWN_PAIRS,
          })}
        </p>
      ) : null}
    </div>
  )
}

/** Icon button that scores a promoter again from the current data. */
export function AffiliateRescoreButton(props: {
  rescoring: boolean
  disabled: boolean
  onRescore: () => void
}) {
  const { t } = useTranslation()
  return (
    <Button
      size='sm'
      variant='ghost'
      disabled={props.disabled}
      onClick={props.onRescore}
      aria-label={t('Re-score')}
      title={t('Re-score')}
    >
      <RefreshCw
        className={cn('size-4', props.rescoring && 'animate-spin')}
        aria-hidden='true'
      />
    </Button>
  )
}

function RiskPairLine(props: { pair: AffiliateRiskPair }) {
  const { t } = useTranslation()
  const pair = props.pair
  const signals = pair.signals.map((signal) => {
    if (signal === 'shared_ip' && pair.shared_ip) {
      const evidence = `${t(AFFILIATE_RISK_SIGNAL_LABEL_KEYS[signal])} ${pair.shared_ip}`
      // The IP is kept once seen, so say when it was first recorded.
      return pair.evidence_time
        ? t('{{evidence}} (recorded {{date}})', {
            evidence,
            date: formatTimestampToDate(pair.evidence_time),
          })
        : evidence
    }
    if (signal === 'registered_within_day') {
      return t('Registered {{gap}} apart', {
        gap: formatRegistrationGap(pair.registration_gap_seconds, t),
      })
    }
    return t(AFFILIATE_RISK_SIGNAL_LABEL_KEYS[signal])
  })
  return (
    <div className='flex flex-wrap items-baseline gap-x-1.5'>
      <span className='font-medium'>
        {pair.invitee_username || `#${pair.invitee_id}`}
      </span>
      <span className='text-muted-foreground font-mono'>
        #{pair.invitee_id}
      </span>
      <span className='font-semibold tabular-nums'>+{pair.score}</span>
      <span className='text-muted-foreground'>
        {signals.join(' · ')} · {formatCents(pair.commission_cents)}
      </span>
    </div>
  )
}

function formatRegistrationGap(
  seconds: number,
  t: (key: string, options?: Record<string, unknown>) => string
): string {
  const gap = Math.abs(seconds)
  if (gap < 3600) {
    return t('{{n}} min', { n: Math.max(1, Math.round(gap / 60)) })
  }
  return t('{{n}} h', { n: Math.round(gap / 3600) })
}

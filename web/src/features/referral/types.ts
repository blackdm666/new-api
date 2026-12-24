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
export const AFFILIATE_COMMISSION_STATUS = {
  PENDING: 1,
  APPROVED: 2,
  REJECTED: 3,
  LIMIT_REACHED: 4,
} as const

export type AffiliateCommissionStatus =
  (typeof AFFILIATE_COMMISSION_STATUS)[keyof typeof AFFILIATE_COMMISSION_STATUS]

export type ApiResponse<T = unknown> = {
  success?: boolean
  message?: string
  data?: T
}

export type PaginatedResponse<T> = {
  items: T[]
  total: number
}

export type AffiliateSummary = {
  auto_approve: boolean
  /** False when commission-to-balance transfers wait for administrator review. */
  transfer_auto_approve?: boolean
  /** Commission frozen by transfers that are waiting for review. */
  pending_transfer_cents?: number
  available_quota: number
  available_cents: number
  total_approved_quota: number
  pending_commission_cents: number
  approved_commission_cents: number
  invite_count: number
  effective_invitee_count: number
  commission_record_count: number
  /** Commission-eligible top-ups per invitee; 0 means unlimited. */
  invitee_top_up_limit: number
  rate_basis_points: number
  default_rate_basis_points: number
  group_rates: Record<string, number>
  tier_name: string
  upgrade_eligible: boolean
  /** True when the promoter is already on the top tier. */
  highest_tier_reached: boolean
  next_tier_name: string
  next_tier_rate_basis_points: number
  /**
   * Overall upgrade progress in [0, 1]: the larger of the effective top-up
   * user ratio and the effective top-up amount ratio, capped at 1. Invitee
   * top-up amounts are not exposed to promoters.
   */
  upgrade_progress_ratio: number
}

export type AffiliateCommission = {
  id: number
  inviter_id: number
  invitee_id: number
  topup_id: number
  trade_no: string
  topup_amount_cents: number
  rate_basis_points: number
  inviter_group: string
  tier_name: string
  commission_cents: number
  commission_quota: number
  status: AffiliateCommissionStatus
  reject_reason?: string
  operator_id?: number
  approved_time?: number
  created_time: number
  updated_time: number
  inviter_username?: string
  inviter_display_name?: string
  inviter_remark?: string
  invitee_username?: string
  invitee_display_name?: string
  invitee_remark?: string
}

/**
 * Promoter-facing commission row. The backend masks the invitee username and
 * omits top-up amounts, order numbers and user ids.
 */
export type AffiliateInviterCommission = {
  /** The promoter's own commission record id, used as a row key. */
  id: number
  invitee_username: string
  commission_cents: number
  status: AffiliateCommissionStatus
  reject_reason?: string
  approved_time: number
  created_time: number
}

/** Promoter-facing invitee row with a masked username. */
export type AffiliateInviteeStats = {
  username: string
  created_at: number
  is_new: boolean
  commission_cents: number
  last_commission_time: number
}

export type AdminAffiliateInviteRecord = {
  inviter_id: number
  inviter_username: string
  inviter_display_name: string
  inviter_remark: string
  invitee_id: number
  invitee_username: string
  invitee_display_name: string
  created_at: number
  is_new: boolean
  topup_count: number
  topup_amount_cents: number
  commission_cents: number
  last_topup_time: number
}

export type AffiliateAdminSummary = {
  pending_count: number
  pending_cents: number
  pending_transfer_count?: number
  pending_transfer_cents?: number
  approved_cents: number
  total_invitee_count: number
  effective_invitee_count: number
  topup_cents: number
  commission_record_count: number
}

export const AFFILIATE_TRANSFER_STATUS = {
  PENDING: 1,
  APPROVED: 2,
  REJECTED: 3,
  CANCELLED: 4,
  // Set aside by an administrator: the amount stays frozen and the API
  // presents the transfer to the requester as pending review.
  IGNORED: 5,
} as const

export type AffiliateTransferStatus =
  (typeof AFFILIATE_TRANSFER_STATUS)[keyof typeof AFFILIATE_TRANSFER_STATUS]

export type AffiliateRiskSignal =
  | 'shared_ip'
  | 'same_user_agent'
  | 'registered_within_day'
  | 'inviter_idle'
  | 'similar_name'
  | 'video_only'

export type AffiliateRiskPair = {
  invitee_id: number
  invitee_username: string
  score: number
  signals: AffiliateRiskSignal[]
  shared_ip?: string
  /** When the shared IP was first recorded for the pair. */
  evidence_time?: number
  /** Invitee registration time minus inviter registration time. */
  registration_gap_seconds: number
  commission_cents: number
}

/** Self-referral evidence; only returned to administrators. */
export type AffiliateRiskDetail = {
  invitee_count: number
  single_invitee: boolean
  invitee_cluster_count: number
  suspicious_commission_cents: number
  /** Approved commission of all evaluated invitees; absent on older scores. */
  total_commission_cents?: number
  pairs: AffiliateRiskPair[]
}

export type AffiliateTransfer = {
  id: number
  user_id: number
  request_id: string
  amount_cents: number
  amount_quota: number
  balance_cents_before: number
  balance_cents_after: number
  quota_before: number
  quota_after: number
  /** Missing on records returned by older servers, which were all credited. */
  status?: AffiliateTransferStatus
  operator_id?: number
  reviewed_time?: number
  reject_reason?: string
  risk_score?: number
  risk_evaluated_time?: number
  risk?: AffiliateRiskDetail
  created_time: number
  username?: string
  remark?: string
  display_name?: string
}

export type AffiliateUpgradeCandidate = {
  inviter_id: number
  username: string
  display_name: string
  remark?: string
  current_group: string
  effective_invitee_count: number
  threshold: number
  effective_top_up_amount_cents: number
  top_up_amount_threshold_cents: number
  eligible_by_invitees: boolean
  eligible_by_top_up_amount: boolean
  next_group: string
  next_rate_basis_points: number
  /** Effective top-up amount of the single largest invitee. */
  top_invitee_top_up_amount_cents?: number
  /** The promoter's stored self-referral score, once they have been scored. */
  risk_score?: number
  risk_evaluated_time?: number
  risk?: AffiliateRiskDetail
}

export type AffiliateUpgradeNotice = {
  id: number
  inviter_id: number
  inviter_username?: string
  inviter_remark?: string
  threshold: number
  effective_invitee_count: number
  top_up_amount_threshold_cents: number
  effective_top_up_amount_cents: number
  attempt_count: number
  last_attempt_time: number
  next_attempt_time: number
  dead_letter_time: number
  last_error: string
  created_time: number
  sent_time: number
}

export const AFFILIATE_PAYOUT_STATUS = {
  PENDING: 1,
  APPROVED: 2,
  PAID: 3,
  REJECTED: 4,
  CANCELLED: 5,
  PROCESSING: 6,
  // Closed by an administrator without payout; the API presents it to the
  // applicant as approved, so it only appears in admin views.
  CLOSED: 7,
} as const

export type AffiliatePayoutStatus =
  (typeof AFFILIATE_PAYOUT_STATUS)[keyof typeof AFFILIATE_PAYOUT_STATUS]

export type AffiliatePayout = {
  id: number
  user_id: number
  request_id: string
  amount_cents: number
  amount_quota: number
  payment_method: 'alipay' | 'bank'
  account_name: string
  account: string
  account_last4: string
  status: AffiliatePayoutStatus
  eligible_settlement_time: number
  reject_reason?: string
  payment_reference?: string
  disbursement_mode?: 'manual' | 'alipay_direct'
  provider_order_id?: string
  provider_fund_order_id?: string
  provider_status?: string
  provider_error_code?: string
  provider_error_message?: string
  payment_attempt?: number
  processing_time?: number
  operator_id?: number
  reviewed_time?: number
  paid_time?: number
  cancelled_time?: number
  created_time: number
  updated_time: number
  username?: string
  remark?: string
  display_name?: string
  /** The requester's stored self-referral score; only sent to reviewers. */
  risk_score?: number
  risk_evaluated_time?: number
  risk?: AffiliateRiskDetail
}

export type AffiliatePayoutSummary = {
  available_quota: number
  available_cents: number
  frozen_quota: number
  frozen_cents: number
  minimum_cents: number
  settlement_day: number
  next_settlement_time: number
  is_settlement_day: boolean
}

export type AffiliatePayoutAdminSummary = {
  pending_count: number
  approved_count: number
  processing_count: number
  pending_cents: number
  approved_cents: number
  processing_cents: number
  paid_cents: number
}

export type AffiliateAlipayPayoutProviderStatus = {
  enabled: boolean
  configured: boolean
}

export type AffiliateAlipayPayoutSettings =
  AffiliateAlipayPayoutProviderStatus & {
    app_id: string
    transfer_title: string
    private_key_configured: boolean
    app_certificate_configured: boolean
    alipay_public_certificate_configured: boolean
    alipay_root_certificate_configured: boolean
  }

export type UpdateAffiliateAlipayPayoutSettingsPayload = {
  enabled: boolean
  app_id: string
  private_key: string
  app_certificate: string
  alipay_public_certificate: string
  alipay_root_certificate: string
  transfer_title: string
  clear_keys?: boolean
}

export type AffiliatePayoutCreatePayload = {
  request_id: string
  amount_cents: number
  payment_method: 'alipay'
  account_name: string
  account: string
}

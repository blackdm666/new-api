package model

import (
	"github.com/QuantumNous/new-api/common"
)

// AffiliateInviterRisk is the latest self-referral score of a promoter. It is
// refreshed whenever the promoter asks for money (balance transfer or payout)
// or a reviewer re-scores them, and is shown wherever a reviewer decides about
// that promoter: payouts and tier upgrades.
type AffiliateInviterRisk struct {
	Id                  int                  `json:"id"`
	InviterId           int                  `json:"inviter_id" gorm:"not null;uniqueIndex"`
	Score               int                  `json:"score" gorm:"not null;default:0"`
	Detail              string               `json:"-" gorm:"type:text"`
	InviteeClusterCount int                  `json:"invitee_cluster_count" gorm:"not null;default:0"`
	EvaluatedTime       int64                `json:"evaluated_time" gorm:"bigint;not null;default:0"`
	Risk                *AffiliateRiskDetail `json:"risk,omitempty" gorm:"-"`
}

// AffiliateRiskEvidence keeps what was once seen for an inviter/invitee pair.
// Login sessions and request logs expire and usernames can be changed, so
// without it a promoter could wait and resubmit to get a lower score.
type AffiliateRiskEvidence struct {
	Id        int `json:"id"`
	InviterId int `json:"inviter_id" gorm:"not null;uniqueIndex:idx_affiliate_risk_evidence_pair,priority:1"`
	InviteeId int `json:"invitee_id" gorm:"not null;uniqueIndex:idx_affiliate_risk_evidence_pair,priority:2"`
	// SharedIp is the first cold IP both accounts were seen on; SharedIpTime is
	// when it was recorded.
	SharedIp      string `json:"shared_ip" gorm:"type:varchar(64);not null;default:''"`
	SharedIpTime  int64  `json:"shared_ip_time" gorm:"bigint;not null;default:0"`
	SameUserAgent bool   `json:"same_user_agent" gorm:"not null"`
	SimilarName   bool   `json:"similar_name" gorm:"not null"`
	VideoOnly     bool   `json:"video_only" gorm:"not null"`
	CreatedTime   int64  `json:"created_time" gorm:"bigint;autoCreateTime"`
	UpdatedTime   int64  `json:"updated_time" gorm:"bigint;autoUpdateTime"`
}

// GetAffiliateInviterRisks returns the stored score of each promoter that has
// been scored, keyed by user id, with the evidence decoded for reviewers.
func GetAffiliateInviterRisks(inviterIds []int) (map[int]*AffiliateInviterRisk, error) {
	risks := map[int]*AffiliateInviterRisk{}
	if len(inviterIds) == 0 {
		return risks, nil
	}
	rows := []*AffiliateInviterRisk{}
	if err := DB.Where("inviter_id IN ?", inviterIds).Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, row := range rows {
		if row.Detail != "" {
			detail := &AffiliateRiskDetail{}
			if err := common.UnmarshalJsonStr(row.Detail, detail); err == nil {
				row.Risk = detail
			}
		}
		risks[row.InviterId] = row
	}
	return risks, nil
}

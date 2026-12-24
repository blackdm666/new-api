package model

import (
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// AffiliateUpgradeIgnore records that an administrator set a promoter aside in
// the upgrade review queue without upgrading them. It is keyed by the target
// tier: the promoter leaves the queue for that tier, keeps earning at the
// current rate and is not notified.
type AffiliateUpgradeIgnore struct {
	Id          int    `json:"id"`
	InviterId   int    `json:"inviter_id" gorm:"uniqueIndex:idx_affiliate_upgrade_ignore;not null"`
	TargetGroup string `json:"target_group" gorm:"type:varchar(64);uniqueIndex:idx_affiliate_upgrade_ignore;not null"`
	OperatorId  int    `json:"operator_id" gorm:"not null;default:0"`
	Note        string `json:"note" gorm:"type:varchar(255);default:''"`
	CreatedTime int64  `json:"created_time" gorm:"bigint;autoCreateTime"`
}

// IgnoreAffiliateUpgrade removes a promoter from the upgrade review queue for
// the tier they currently qualify for. Only a promoter the queue would list
// can be ignored, and expectedNextGroup must match that tier so a stale page
// cannot dismiss a different upgrade.
func IgnoreAffiliateUpgrade(inviterId int, expectedNextGroup string, operatorId int, note string) error {
	note = strings.TrimSpace(note)
	if len([]rune(note)) > affiliateReviewNoteMaxRunes {
		return ErrAffiliateReviewNoteTooLong
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		policy := getAffiliatePolicy()
		if !policy.Enabled {
			return ErrAffiliateUpgradeNotEligible
		}
		user := &User{}
		if err := lockForUpdate(tx).Where("id = ?", inviterId).First(user).Error; err != nil {
			return err
		}
		target, ok := affiliateUpgradeTargetForPolicy(policy, user.Group)
		if !ok || strings.TrimSpace(expectedNextGroup) != target.Group {
			return ErrAffiliateUpgradeNotEligible
		}
		metrics, err := getAffiliateUpgradeMetrics(tx, inviterId)
		if err != nil {
			return err
		}
		if !affiliateUpgradeTargetReached(target, metrics) {
			return ErrAffiliateUpgradeNotEligible
		}
		return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&AffiliateUpgradeIgnore{
			InviterId:   inviterId,
			TargetGroup: target.Group,
			OperatorId:  operatorId,
			Note:        note,
		}).Error
	})
}

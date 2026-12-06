package authz

// 88API: operations that move money or change what a user pays. No built-in
// role receives them by default; the root user grants them per administrator.
const (
	ResourceFunds = "funds"

	ActionQuotaAdjust   = "quota_adjust"
	ActionTopupComplete = "topup_complete"
	ActionRedemption    = "redemption"
	ActionSubscription  = "subscription"
	ActionUserGroup     = "user_group"
)

var (
	FundsQuotaAdjust   = Permission{Resource: ResourceFunds, Action: ActionQuotaAdjust}
	FundsTopupComplete = Permission{Resource: ResourceFunds, Action: ActionTopupComplete}
	FundsRedemption    = Permission{Resource: ResourceFunds, Action: ActionRedemption}
	FundsSubscription  = Permission{Resource: ResourceFunds, Action: ActionSubscription}
	FundsUserGroup     = Permission{Resource: ResourceFunds, Action: ActionUserGroup}
)

func init() {
	RegisterResource(ResourceDefinition{
		Resource: ResourceFunds,
		LabelKey: "Funds Operations",
		Actions: []ActionDefinition{
			{
				Action:         ActionQuotaAdjust,
				LabelKey:       "Adjust user balance",
				DescriptionKey: "Add to, subtract from, or override a user's balance.",
			},
			{
				Action:         ActionTopupComplete,
				LabelKey:       "Complete top-up orders manually",
				DescriptionKey: "Mark an unpaid top-up order as completed, which credits the user.",
			},
			{
				Action:         ActionRedemption,
				LabelKey:       "Manage redemption codes",
				DescriptionKey: "View, create, edit, and delete redemption codes.",
			},
			{
				Action:         ActionSubscription,
				LabelKey:       "Manage subscriptions",
				DescriptionKey: "Edit subscription plans and grant, reset, or revoke user subscriptions.",
			},
			{
				Action:         ActionUserGroup,
				LabelKey:       "Change user group",
				DescriptionKey: "Move a user to another group, which changes the prices the user pays.",
			},
		},
	})
}

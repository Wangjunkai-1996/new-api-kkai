package authz

const ResourceInvitationCashout = "invitation_cashout"

var (
	CashoutRead      = Permission{ResourceInvitationCashout, ActionRead}
	CashoutReview    = Permission{ResourceInvitationCashout, "review"}
	CashoutPay       = Permission{ResourceInvitationCashout, "pay"}
	CashoutReconcile = Permission{ResourceInvitationCashout, "reconcile"}
	CashoutAudit     = Permission{ResourceInvitationCashout, "audit"}
	CashoutConfigure = Permission{ResourceInvitationCashout, "configure"}
)

func init() {
	RegisterResource(ResourceDefinition{Resource: ResourceInvitationCashout, LabelKey: "Invitation cashouts", Actions: []ActionDefinition{
		{Action: ActionRead, LabelKey: "View invitation cashouts"},
		{Action: "review", LabelKey: "Review invitation cashouts"},
		{Action: "pay", LabelKey: "Pay invitation cashouts"},
		{Action: "reconcile", LabelKey: "Reconcile invitation cashouts"},
		{Action: "audit", LabelKey: "Audit cashout evidence"},
		{Action: "configure", LabelKey: "Configure invitation cashouts"},
	}})
}

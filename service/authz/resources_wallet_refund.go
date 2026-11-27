package authz

const ResourceWalletRefund = "wallet_refund"

var (
	WalletRefundRead   = Permission{ResourceWalletRefund, ActionRead}
	WalletRefundManage = Permission{ResourceWalletRefund, "manage"}
	WalletRefundSettle = Permission{ResourceWalletRefund, "settle"}
)

func init() {
	RegisterResource(ResourceDefinition{Resource: ResourceWalletRefund, LabelKey: "Wallet refunds", Actions: []ActionDefinition{
		{Action: ActionRead, LabelKey: "View wallet refunds"}, {Action: "manage", LabelKey: "Manage wallet refunds"}, {Action: "settle", LabelKey: "Settle wallet refunds"},
	}})
}

package service

import (
	"errors"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service/authz"
	"gorm.io/gorm"
)

type RefundActionInput struct {
	HistoricalPayment *model.WalletRefundHistoricalPayment `json:"historical_payment,omitempty"`
	ExpectedVersion   int64                                `json:"expected_version"`
	Reason            string                               `json:"reason"`
	EvidenceRef       string                               `json:"evidence_ref"`
	ProviderRefundID  string                               `json:"provider_refund_id"`
	TransactionID     string                               `json:"transaction_id"`
	Currency          string                               `json:"currency"`
	AmountMinor       string                               `json:"amount_minor"`
	ObservedState     string                               `json:"observed_state"`
	ObservedAt        int64                                `json:"observed_at"`
	TopUpID           int                                  `json:"top_up_id"`
	Kind              string                               `json:"kind"`
}

func RefundReason(s string) (string, error) {
	s = strings.Trim(strings.ReplaceAll(s, "\r\n", "\n"), " \t\n\r\v\f")
	if s == "" || !utf8.ValidString(s) || utf8.RuneCountInString(s) > 500 {
		return "", ErrRefundInvalid
	}
	for _, r := range s {
		if r != '\n' && unicode.IsControl(r) {
			return "", ErrRefundInvalid
		}
	}
	return s, nil
}
func refundRef(s string, limit int) bool {
	return strings.TrimSpace(s) != "" && len(s) <= limit && utf8.ValidString(s) && strings.IndexFunc(s, unicode.IsControl) < 0
}

func recordAdminWalletPayout(tx *gorm.DB, scope RefundScope, item model.WalletRefundItem, source string, in RefundActionInput) error {
	if in.ProviderRefundID != "" {
		if source != "" {
			return recordRedemptionPayout(tx, scope, item, source, in)
		}
		return persistRefundEvidence(tx, scope, item, in, "refunded", true)
	}
	// This is an administrator's report. Keep its local audit identity separate
	// from a channel's refund reference, which was not supplied.
	event := model.WalletPaymentReceiptKey("wallet-admin-payout", "", "", item.ID)
	kind := "redemption_paid"
	if source == "" {
		if err := verifyRefundCapacity(tx, item, ""); err != nil {
			return err
		}
		source, kind = event, "refunded"
	}
	return tx.Create(&model.WalletRefundEvidence{
		UserID: scope.UserID, TopUpID: item.TopUpID, ActorID: scope.ActorID,
		EventKey: event, ExternalKey: source, Kind: kind, Currency: item.Currency, AmountMinor: item.RefundMinor,
		EvidenceRef: in.EvidenceRef, ObservedAt: in.ObservedAt, CreatedAt: in.ObservedAt,
	}).Error
}

// The redeemed record serializes offline payouts for its owner. The frozen
// funding lot binds this case item to the same credit and remaining balance.
func lockRedemptionPayout(tx *gorm.DB, userID int, item model.WalletRefundItem) (string, error) {
	suffix, ok := strings.CutPrefix(item.TransactionID, "redemption:")
	id, err := strconv.Atoi(suffix)
	if !ok || err != nil || id <= 0 || strconv.Itoa(id) != suffix || item.TopUpID != 0 ||
		item.LotID <= 0 || item.Provider != model.PaymentProviderRedemption || item.ClearQuota <= 0 ||
		item.Currency != "CNY" || item.Exponent != 2 || item.RefundMinor <= 0 || item.PriceNumerator <= 0 || item.PriceDenominator <= 0 {
		return "", model.ErrWalletRefundEvidence
	}
	if _, err := item.SnapshotGross(); err != nil {
		return "", model.ErrWalletRefundEvidence
	}
	hold := tx.Model(&model.WalletRefundFundingHold{}).Select("lot_id").
		Where("operation_id = ? AND user_id = ? AND quota = ? AND state = ?", item.ID, userID, item.ClearQuota, "held")
	lot := tx.Model(&model.WalletRefundFundingLot{}).Select("id").
		Where("id = ? AND id IN (?) AND user_id = ? AND top_up_id = 0 AND source_kind IN ? AND source_key = ? AND completed_at = ?",
			item.LotID, hold, userID, []string{"unknown", "redemption"}, item.TransactionID, item.CompletedAt).
		Where("consumed_quota = ? AND total_quota - consumed_quota = ? AND frozen_quota >= ?", item.ConsumedQuota, item.ClearQuota, item.ClearQuota)
	// The signed quote and freeze already verified the face and redemption time.
	// Administrators can later edit the code's face or archive the used record.
	var record model.Redemption
	if err := model.LockRefundRow(tx).Unscoped().Select("id").
		Where("id = ? AND used_user_id = ? AND EXISTS (?)", id, userID, lot).Take(&record).Error; err != nil {
		return "", err
	}
	source := model.WalletPaymentReceiptKey("redemption-source", strconv.Itoa(userID), strconv.FormatInt(item.LotID, 10), item.TransactionID)
	var paid int64
	if err := tx.Model(&model.WalletRefundEvidence{}).Where("external_key = ? AND kind = ?", source, "redemption_paid").Count(&paid).Error; err != nil {
		return "", err
	}
	if paid != 0 {
		return "", model.ErrWalletRefundConflict
	}
	return source, nil
}

// A transfer reference can settle exactly one redemption across every wallet.
func recordRedemptionPayout(tx *gorm.DB, scope RefundScope, item model.WalletRefundItem, source string, in RefundActionInput) error {
	if in.AmountMinor != strconv.FormatInt(item.RefundMinor, 10) || in.Currency != item.Currency || in.TransactionID != item.TransactionID ||
		in.ObservedAt < item.ClaimedAt || in.ObservedAt > common.GetTimestamp()+60 ||
		!refundRef(in.ProviderRefundID, 191) || !refundRef(in.EvidenceRef, 255) {
		return model.ErrWalletRefundEvidence
	}
	event := model.WalletPaymentReceiptKey("redemption-transfer", "", "", in.ProviderRefundID)
	var used int64
	if err := tx.Model(&model.WalletRefundEvidence{}).Where("event_key = ?", event).Count(&used).Error; err != nil {
		return err
	}
	if used != 0 {
		return model.ErrWalletRefundConflict
	}
	return tx.Create(&model.WalletRefundEvidence{
		UserID: scope.UserID, ActorID: scope.ActorID, EventKey: event, ExternalKey: source, Kind: "redemption_paid",
		Currency: item.Currency, AmountMinor: item.RefundMinor, ProviderRefundID: strings.TrimSpace(in.ProviderRefundID),
		EvidenceRef: in.EvidenceRef, ObservedAt: in.ObservedAt, Reason: in.Reason, CreatedAt: common.GetTimestamp(),
	}).Error
}

func persistRefundEvidence(tx *gorm.DB, scope RefundScope, item model.WalletRefundItem, in RefundActionInput, kind string, exact bool) error {
	minor, err := strconv.ParseInt(in.AmountMinor, 10, 64)
	if err != nil || strconv.FormatInt(minor, 10) != in.AmountMinor || minor < 0 || minor > item.PaidMinor || in.Currency != item.Currency || in.TransactionID != item.TransactionID || in.ObservedAt <= 0 || in.ObservedAt > common.GetTimestamp()+60 || !refundRef(in.ProviderRefundID, 191) || !refundRef(in.EvidenceRef, 255) {
		return model.ErrWalletRefundEvidence
	}
	if exact && minor != item.RefundMinor {
		return model.ErrWalletRefundEvidence
	}
	external := model.WalletPaymentReceiptKey(item.Provider, item.ProviderAccount, item.Environment, in.ProviderRefundID)
	var history []model.WalletRefundEvidence
	if err = tx.Where("external_key = ?", external).Order("id").Find(&history).Error; err != nil {
		return err
	}
	// Prior adjustments already reduced the signed quote. A matching channel
	// payment first observed afterwards may reconcile the pending payout.
	for _, old := range history {
		if old.UserID != scope.UserID || old.TopUpID != item.TopUpID || old.Currency != in.Currency || old.AmountMinor != minor {
			return model.ErrWalletRefundEvidence
		}
		if old.Kind == "admin_payout_link" {
			if !exact && kind == "external_refund" {
				return nil
			}
			return model.ErrWalletRefundEvidence
		}
		if old.Kind == kind {
			if exact || old.EvidenceRef != in.EvidenceRef {
				return model.ErrWalletRefundConflict
			}
			return nil
		}
		if old.Kind == "paid_check" || kind == "paid_check" {
			continue
		}
		if old.Kind == "refunded" && kind == "external_refund" {
			return nil
		}
		if exact && old.Kind == "external_refund" && old.ID > item.EvidenceThroughID && old.ObservedAt <= in.ObservedAt {
			continue
		}
		if old.Kind != "in_flight" || old.ObservedAt > in.ObservedAt {
			return model.ErrWalletRefundEvidence
		}
	}
	// A later channel statement can describe the same payout that the
	// administrator registered without a reference. Link the statement to
	// the local registration before treating another equal amount as new.
	if !exact && (kind == "external_refund" || kind == "in_flight") {
		local := tx.Table("wallet_refund_evidences AS registration").
			Where("registration.user_id = ? AND registration.top_up_id = ? AND registration.kind = ? AND registration.provider_refund_id = ''", scope.UserID, item.TopUpID, "refunded").
			Where("registration.currency = ? AND registration.amount_minor = ?", item.Currency, minor).
			Where("NOT EXISTS (SELECT 1 FROM wallet_refund_evidences link WHERE link.kind = ? AND link.evidence_ref = registration.evidence_ref)", "admin_payout_link")
		linkRequested := strings.HasPrefix(in.EvidenceRef, "admin-payout:")
		if linkRequested {
			local = local.Where("registration.evidence_ref = ?", in.EvidenceRef)
		}
		var payout model.WalletRefundEvidence
		if err := local.Limit(1).Find(&payout).Error; err != nil {
			return err
		}
		if payout.ID != 0 || linkRequested {
			if payout.ID == 0 || !linkRequested || kind != "external_refund" {
				return model.ErrWalletRefundEvidence
			}
			return tx.Create(&model.WalletRefundEvidence{
				UserID: scope.UserID, TopUpID: item.TopUpID, ActorID: scope.ActorID,
				EventKey:    model.WalletPaymentReceiptKey("wallet-admin-payout-link", "", "", payout.ExternalKey),
				ExternalKey: external, Kind: "admin_payout_link", Currency: item.Currency, AmountMinor: minor,
				ProviderRefundID: in.ProviderRefundID, EvidenceRef: in.EvidenceRef, Reason: in.Reason,
				ObservedAt: in.ObservedAt, CreatedAt: common.GetTimestamp(),
			}).Error
		}
	}
	if exact {
		// An in-flight observation of this very payout is replaced by its final
		// observation. Other payouts and chargebacks still occupy their cash.
		if err := verifyRefundCapacity(tx, item, external); err != nil {
			return err
		}
	}
	eventKey, err := refundDigest([]string{external, kind})
	if err != nil {
		return err
	}
	ev := model.WalletRefundEvidence{UserID: scope.UserID, TopUpID: item.TopUpID, ActorID: scope.ActorID, ExternalKey: external, EventKey: eventKey, Kind: kind, AmountMinor: minor, Currency: item.Currency, ProviderRefundID: in.ProviderRefundID, EvidenceRef: in.EvidenceRef, ObservedAt: in.ObservedAt, Reason: in.Reason, CreatedAt: common.GetTimestamp()}
	return tx.Create(&ev).Error
}

func verifyRefundCapacity(tx *gorm.DB, item model.WalletRefundItem, replacing string) error {
	occupied, unresolved, err := model.WalletRefundOccupancy(tx, item.TopUpID, replacing)
	if err != nil {
		return err
	}
	fees, err := model.WalletRefundSettledFees(tx, []int{item.TopUpID})
	if err != nil {
		return err
	}
	if fees[item.TopUpID] > item.PaidMinor-occupied {
		return model.ErrWalletRefundEvidence
	}
	available, err := model.WalletRefundCashMinor(item.PaidMinor, item.ConsumedQuota, item.PriceNumerator, item.PriceDenominator, occupied+fees[item.TopUpID])
	if err != nil || unresolved {
		return model.ErrWalletRefundEvidence
	}
	gross, err := item.SnapshotGross()
	if err != nil || available < gross {
		return model.ErrWalletRefundEvidence
	}
	return nil
}

func verifyRefundFailure(item model.WalletRefundItem, in RefundActionInput, now int64) error {
	if in.ObservedState != "failed" || in.TransactionID != item.TransactionID ||
		item.ClaimedAt <= 0 || in.ObservedAt < item.ClaimedAt ||
		in.ObservedAt <= item.LastUncertainAt || in.ObservedAt > now {
		return model.ErrWalletRefundEvidence
	}
	return nil
}

// Cancellation releases the wallet hold because this refund item was not
// paid. A later chargeback or refund on the original payment can reduce the
// next quote, but it must not make an unpaid item impossible to cancel.
func verifyRefundCancellationEvidence(tx *gorm.DB, item model.WalletRefundItem) error {
	_, unresolved, err := model.WalletRefundOccupancy(tx, item.TopUpID, "")
	if err != nil {
		return err
	}
	if unresolved {
		return model.ErrWalletRefundEvidence
	}
	// A successful refund first recorded after the quote might be this
	// item's payout. Reconcile it before releasing either wallet hold.
	var count int64
	if err := tx.Model(&model.WalletRefundEvidence{}).
		Where("top_up_id = ? AND id > ? AND amount_minor > 0 AND kind IN ?",
			item.TopUpID, item.EvidenceThroughID, []string{"external_refund", "refunded"}).
		Count(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return model.ErrWalletRefundEvidence
	}
	return nil
}

func checkRefundAuthority(tx *gorm.DB, scope RefundScope, permission authz.Permission) error {
	var actor, target model.User
	if err := tx.Select("id", "role", "status", "tenant_id").First(&actor, scope.ActorID).Error; err != nil {
		return err
	}
	if err := tx.Select("id", "role", "tenant_id").First(&target, scope.UserID).Error; err != nil {
		return err
	}
	if actor.TenantID != 0 || target.TenantID != 0 || actor.Status != common.UserStatusEnabled || actor.Role < common.RoleAdminUser || (actor.Role != common.RoleRootUser && actor.Role <= target.Role) || !authz.Can(actor.Id, actor.Role, permission) {
		return ErrRefundForbidden
	}
	return nil
}

func RefundAction(db *gorm.DB, scope RefundScope, caseID, itemID, action, key string, in RefundActionInput) (string, error) {
	if action == "mark-paid" && (in != (RefundActionInput{ExpectedVersion: in.ExpectedVersion, ProviderRefundID: in.ProviderRefundID}) ||
		in.ProviderRefundID != "" && !refundRef(in.ProviderRefundID, 191)) {
		return "", ErrRefundInvalid
	}
	if action == "evidence" {
		switch in.Kind {
		case "historical_payment":
			if in.HistoricalPayment == nil || in.TopUpID <= 0 || in.HistoricalPayment.TopUpID != in.TopUpID ||
				in.AmountMinor != "" || in.Currency != "" {
				return "", ErrRefundInvalid
			}
		case "in_flight", "external_refund", "chargeback", "failed", "paid_check":
		default:
			return "", ErrRefundInvalid
		}
	}
	contextKey := action + "/" + caseID + "/" + itemID
	digest, err := refundDigest(in)
	if err != nil {
		return "", err
	}
	if in.Reason != "" || action == "evidence" {
		if _, err = RefundReason(in.Reason); err != nil {
			return "", err
		}
	}
	changed := []model.WalletRefundItem{}
	err = refundWriteTransaction(db, func(tx *gorm.DB) error {
		// An invoice also locks the source payment before reading refund items.
		// Acquire it before the first consistent read under MySQL repeatable read.
		if itemID != "" || action == "evidence" {
			payment := model.LockRefundRow(tx).Model(&model.TopUp{}).Where("user_id = ? AND tenant_id = 0", scope.UserID)
			if itemID != "" {
				payment = payment.Where("id IN (?)", tx.Model(&model.WalletRefundItem{}).Select("top_up_id").Where("id = ? AND case_id = ?", itemID, caseID))
			} else {
				payment = payment.Where("id = ?", in.TopUpID)
			}
			var source model.TopUp
			result := payment.Select("id").Limit(1).Find(&source)
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected == 0 && (itemID == "" || action == "evidence") {
				return gorm.ErrRecordNotFound
			}
		}
		permission := authz.WalletRefundSettle
		if action == "cancel-prepare" || action == "mark-paid" {
			permission = authz.WalletRefundManage
		}
		if err := checkRefundAuthority(tx, scope, permission); err != nil {
			return err
		}
		if _, e := WalletRefundReplay(tx, scope, key, contextKey, digest); e == nil {
			return nil
		} else if !errors.Is(e, gorm.ErrRecordNotFound) {
			return e
		}
		var c model.WalletRefundCase
		if action == "evidence" && in.Kind == "historical_payment" {
			if err := model.BindWalletRefundHistoricalPaymentTx(tx, scope.UserID, scope.ActorID, *in.HistoricalPayment); err != nil {
				return err
			}
		} else if action == "evidence" {
			order, r, e := model.WalletRefundPayment(tx, scope.UserID, in.TopUpID, common.GetTimestamp(), true)
			if e != nil {
				return e
			}
			item := model.WalletRefundItem{TopUpID: order.Id, TradeNo: order.TradeNo, Provider: r.Provider, ProviderAccount: r.ProviderAccountRef, Environment: r.ProviderEnvironment, TransactionID: r.TransactionID, PaidMinor: r.AmountMinor, Currency: r.Currency}
			if e = persistRefundEvidence(tx, scope, item, in, in.Kind, false); e != nil {
				return e
			}
			if in.Kind != "paid_check" && in.Kind != "failed" {
				if e = model.HoldInvoiceForWalletRefund(tx, item, scope.UserID, common.GetTimestamp()); e != nil {
					return e
				}
			}
		} else {
			if err := model.LockRefundRow(tx).Where("user_id = ? AND id = ?", scope.UserID, caseID).First(&c).Error; err != nil {
				return err
			}
			if action == "cancel-prepare" {
				if _, e := RefundReason(in.Reason); e != nil {
					return e
				}
				if c.Version != in.ExpectedVersion {
					return model.ErrWalletRefundConflict
				}
				if err := requestRefundCancellation(tx, &c); err != nil {
					return err
				}
			} else {
				if c.State != "processing" {
					return model.ErrWalletRefundConflict
				}
				var i model.WalletRefundItem
				if e := model.LockRefundRow(tx).Where("case_id = ? AND id = ?", caseID, itemID).First(&i).Error; e != nil {
					return e
				}
				if i.Version != in.ExpectedVersion || i.RefundMinor <= 0 || i.State == "cancelled" || i.State == "refunded" {
					return model.ErrWalletRefundConflict
				}
				if scope.ActorID != c.ActorID && action == "mark-paid" {
					return ErrRefundForbidden
				}
				if scope.ActorID != c.ActorID && i.State == "pending" && strings.HasPrefix(c.ID, model.WalletRefundFeeCasePrefix) {
					if action != "claim" || in.Reason == "" || !refundRef(in.EvidenceRef, 255) {
						return ErrRefundForbidden
					}
					// Taking over a payout assigned to the initiator requires
					// reconciling its outcome, even if they never opened the form.
					i.State = "claimed"
				}
				var redemptionSource string
				if i.SourceKind == "redemption" {
					var err error
					redemptionSource, err = lockRedemptionPayout(tx, scope.UserID, i)
					if err != nil {
						return err
					}
				} else if _, _, err := model.WalletRefundPayment(tx, scope.UserID, i.TopUpID, common.GetTimestamp(), true); err != nil {
					return err
				}
				switch action {
				case "mark-paid":
					if !i.CanRegisterPayout(scope.ActorID) {
						return model.ErrWalletRefundConflict
					}
					in.ObservedAt, in.ObservedState = common.GetTimestamp(), "succeeded"
					in.EvidenceRef = "admin-payout:" + i.ID
					in.Currency, in.AmountMinor, in.TransactionID = i.Currency, strconv.FormatInt(i.RefundMinor, 10), i.TransactionID
					if i.ClaimedBy == 0 {
						i.ClaimedBy, i.ClaimedAt = scope.ActorID, in.ObservedAt
					}
					if err := recordAdminWalletPayout(tx, scope, i, redemptionSource, in); err != nil {
						if !errors.Is(err, model.ErrWalletRefundEvidence) && !errors.Is(err, model.ErrWalletRefundConflict) {
							return err
						}
						i.State, i.LastUncertainAt = "unknown", in.ObservedAt
					} else {
						i.State = "refunded"
					}
					i.EvidenceRef = in.EvidenceRef
				case "claim":
					if i.State != "pending" && (i.State != "claimed" && i.State != "unknown" || !refundRef(in.EvidenceRef, 255) || in.Reason == "") {
						return model.ErrWalletRefundConflict
					}
					if i.State == "pending" {
						if redemptionSource == "" {
							if err := verifyRefundCapacity(tx, i, ""); err != nil {
								return err
							}
						}
						i.State = "claimed"
					} else {
						// A handoff requires a new channel check before
						// treating a previous attempt as unpaid.
						i.State = "unknown"
						i.LastUncertainAt = common.GetTimestamp()
					}
					i.ClaimedBy = scope.ActorID
					i.ClaimedAt = common.GetTimestamp()
				case "receipt":
					if i.ClaimedBy != scope.ActorID || i.State != "claimed" && i.State != "unknown" {
						return model.ErrWalletRefundConflict
					}
					if !refundRef(in.EvidenceRef, 255) {
						return model.ErrWalletRefundEvidence
					}
					switch in.ObservedState {
					case "succeeded":
						var err error
						if redemptionSource != "" {
							err = recordRedemptionPayout(tx, scope, i, redemptionSource, in)
						} else {
							err = persistRefundEvidence(tx, scope, i, in, "refunded", true)
						}
						switch {
						case err == nil:
							i.State = "refunded"
						case errors.Is(err, model.ErrWalletRefundEvidence), errors.Is(err, model.ErrWalletRefundConflict):
							i.State = "unknown"
							i.LastUncertainAt = common.GetTimestamp()
						default:
							return err
						}
					case "unknown":
						i.State = "unknown"
						i.LastUncertainAt = common.GetTimestamp()
					case "failed":
						if err := verifyRefundFailure(i, in, common.GetTimestamp()); err != nil {
							return err
						}
						i.State = "claimed"
					default:
						return ErrRefundInvalid
					}
					i.EvidenceRef = in.EvidenceRef
				case "cancel":
					if i.ClaimedBy != 0 && i.ClaimedBy != scope.ActorID {
						return model.ErrWalletRefundConflict
					}
					if _, err := RefundReason(in.Reason); err != nil {
						return err
					}
					if i.ClaimedBy != 0 {
						if err := verifyRefundFailure(i, in, common.GetTimestamp()); err != nil {
							return err
						}
					}
					if !refundRef(in.EvidenceRef, 255) || i.State == "unknown" {
						return model.ErrWalletRefundEvidence
					}
					if redemptionSource == "" {
						if err := verifyRefundCancellationEvidence(tx, i); err != nil {
							return err
						}
					}
					i.State = "cancelled"
					i.EvidenceRef = in.EvidenceRef
				default:
					return ErrRefundInvalid
				}
				i.Version++
				if e := tx.Save(&i).Error; e != nil {
					return e
				}
				if i.State == "refunded" || i.State == "cancelled" {
					if i.RebateKind == "wallet" {
						var ids []int
						if err := model.LockRefundRow(tx).Model(&model.User{}).Where("tenant_id = 0 AND id IN ?", []int{c.UserID, i.BeneficiaryID}).Order("id").Pluck("id", &ids).Error; err != nil {
							return err
						}
					}
					commit := i.State == "refunded"
					if err := model.FinishWalletRefundFundsTx(tx, c.UserID, i.ID, commit); err != nil {
						return err
					}
					kind := "refund_release"
					delta := i.ClearQuota
					notify := "release"
					if commit {
						kind = "refund_paid"
						delta = 0
						notify = "commit"
					}
					if err := recordRefundActivity(tx, c.UserID, i, kind, delta, commit); err != nil {
						return err
					}
					if i.RebateKind == "wallet" {
						if err := model.FinishWalletRefundRewardTx(tx, i.ID, commit); err != nil {
							return err
						}
						if i.HeldQuota > 0 {
							kind, delta = "rebate_release", i.HeldQuota
							if commit {
								kind, delta = "rebate_return", -i.HeldQuota
							}
							if err := recordRefundActivity(tx, i.BeneficiaryID, i, kind, delta, false); err != nil {
								return err
							}
						}
					}
					if !i.RewardSynced {
						if err := enqueueRefund(tx.Statement.Context, tx, c.ID, i.ID, notify); err != nil {
							return err
						}
					}
					if err := finalizeRefundCase(tx, &c); err != nil {
						return err
					}
					changed = append(changed, i)
				} else if err := tx.Model(&c).Update("version", gorm.Expr("version + 1")).Error; err != nil {
					return err
				}
			}
		}
		payload, e := common.Marshal(in)
		if e != nil {
			return e
		}
		return tx.Create(&model.WalletRefundCommand{Observation: string(payload), CaseID: caseID, ItemID: itemID, Action: action, ActorID: scope.ActorID, KeyHash: refundCommandKey(scope, contextKey, key), RequestHash: digest, Reason: in.Reason, EvidenceRef: in.EvidenceRef, CreatedAt: common.GetTimestamp()}).Error
	})
	if err != nil {
		if prior, re := WalletRefundReplay(db, scope, key, contextKey, digest); !errors.Is(err, ErrRefundForbidden) && re == nil {
			return prior, nil
		}
		return "", err
	}
	if len(changed) > 0 {
		invalidateRefundWallets(scope.UserID, changed)
	}
	return caseID, nil
}
func finalizeRefundCase(tx *gorm.DB, c *model.WalletRefundCase) error {
	var rows []model.WalletRefundItem
	if err := tx.Where("case_id = ?", c.ID).Find(&rows).Error; err != nil {
		return err
	}
	paid, cancelled := 0, 0
	for _, r := range rows {
		if r.RefundMinor == 0 {
			continue
		}
		switch r.State {
		case "refunded":
			paid++
		case "cancelled":
			cancelled++
		default:
			return tx.Model(c).Update("version", gorm.Expr("version + 1")).Error
		}
	}
	state := "refunded"
	if paid == 0 {
		state = "cancelled"
	} else if cancelled > 0 {
		state = "partially_refunded"
	}
	for _, r := range rows {
		if r.State != "attached" {
			continue
		}
		if err := model.FinishWalletRefundFundsTx(tx, c.UserID, r.ID, cancelled == 0); err != nil {
			return err
		}
		next := "cleared"
		if cancelled > 0 {
			next = "released"
			if e := recordRefundActivity(tx, c.UserID, r, "refund_release", r.ClearQuota, false); e != nil {
				return e
			}
		}
		if err := tx.Model(&r).Updates(map[string]any{"state": next, "version": r.Version + 1}).Error; err != nil {
			return err
		}
	}
	return tx.Model(c).Updates(map[string]any{"state": state, "active_user": nil, "version": c.Version + 1}).Error
}

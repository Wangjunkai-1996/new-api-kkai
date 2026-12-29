package model

// These decisions are shared with the locked posting path. The preview
// reads only committed balances and never reserves a user's entitlements.
func qualityMemberWallet(a MembershipAccount, current, amount, now int64) (int64, error) {
	if a.ExpiresAt <= now || current != a.ID || a.Status == MembershipExpired {
		return amount, nil
	}
	if a.AmountUsed < amount || (a.Status != MembershipActive && a.Status != MembershipExhausted) {
		return 0, ErrQualityReview
	}
	return 0, nil
}

func qualitySubscriptionWallet(c *QualityCharge, sub UserSubscription, epoch, amount, now int64) (int64, error) {
	if amount < 0 || c.OtherRefundedQuota < 0 || c.OtherRefundedQuota > c.ChargedQuota || amount > c.ChargedQuota-c.OtherRefundedQuota || epoch < c.Epoch || c.PriorEpochQuota < 0 || c.PriorEpochQuota > c.ChargedQuota {
		return 0, ErrQualityReview
	}
	if sub.Status != "active" || sub.EndTime <= now || epoch != c.Epoch || sub.NextResetTime > 0 && sub.NextResetTime <= now {
		return amount, nil
	}
	// A legacy reset while tracking was disabled can leave the same
	// epoch on different periods. A strictly later reset is conclusive.
	if c.SettledAtMS > 0 && sub.LastResetTime > c.SettledAtMS/1000 {
		return amount, nil
	}
	// Business corrections consume this charge's current portion first.
	// PriorEpochQuota remains the original split, even after a partial refund.
	current := max(int64(0), c.ChargedQuota-c.PriorEpochQuota-c.OtherRefundedQuota)
	if sub.AmountUsed < current {
		return 0, ErrQualityReview
	}
	return max(int64(0), amount-current), nil
}

func (p *qualityEvidencePage) projectedQualityWallet(c *QualityCharge, amount, at int64) (int64, error) {
	switch c.Source {
	case "wallet":
		return amount, nil
	case "membership":
		a, state := p.accounts[c.AccountID], p.current[c.UserID]
		if a == nil || a.UserID != c.UserID || state == nil {
			return 0, ErrQualityReview
		}
		return qualityMemberWallet(*a, state.CurrentAccountID, amount, at)
	case "subscription":
		var sub UserSubscription
		if row := p.subscriptions[c.AccountID]; row != nil {
			if row.UserId != c.UserID {
				return 0, ErrQualityReview
			}
			sub = *row
		}
		var epoch int64
		if e := p.epochs[c.AccountID]; e != nil {
			epoch = e.Epoch
		}
		return qualitySubscriptionWallet(c, sub, epoch, amount, at)
	}
	return 0, ErrQualityReview
}

// Replay a verified debit as if an incident started at dispatch. No event
// or funds are written and no actual incident amount is inferred.
func (p *qualityEvidencePage) replay(c QualityCharge, at int64) (quota, wallet int64, err error) {
	if err := p.check(c); err != nil {
		return 0, 0, err
	}
	state, _, amount := qualityDecision(c, &QualityEvent{StartAtMS: c.SentAtMS}, "", false)
	switch state {
	case "excluded":
		return 0, 0, nil
	case "pending":
		wallet, err = p.projectedQualityWallet(&c, amount, at)
		return amount, wallet, err
	default:
		return 0, 0, ErrQualityReview
	}
}

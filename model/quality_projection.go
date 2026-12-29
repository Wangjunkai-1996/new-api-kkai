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
	if epoch < c.Epoch || c.PriorEpochQuota < 0 || c.PriorEpochQuota > c.ChargedQuota {
		return 0, ErrQualityReview
	}
	if sub.Status != "active" || sub.EndTime <= now || epoch != c.Epoch || sub.NextResetTime > 0 && sub.NextResetTime <= now {
		return amount, nil
	}
	if c.PriorEpochQuota > 0 && c.OtherRefundedQuota > 0 || c.PriorEpochQuota > amount || sub.AmountUsed < amount-c.PriorEpochQuota {
		return 0, ErrQualityReview
	}
	return c.PriorEpochQuota, nil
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

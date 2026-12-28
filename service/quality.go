package service

import (
	"context"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/model"
)

func QualityWorker(workerID string) BackgroundJob {
	return BackgroundJob{
		Name: "quality-settlement", Interval: 15 * time.Second, RunOnStart: true, WritesData: true, RequiresLeaderLease: true,
		Run: func(ctx context.Context) error {
			if !model.QualityReady() {
				return nil
			}
			ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
			defer cancel()
			lease, err := NewKKAILeaderLeaseStore(model.DB, ImageWorkerLeaderLeaseName).Current(ctx)
			if err != nil {
				return err
			}
			if lease.Holder != workerID || lease.Fence <= 0 {
				return model.ErrMembershipRecoveryFenceLost
			}
			fence := model.MembershipRecoveryLeaderFence{Name: lease.LeaseName, Holder: workerID, Fence: lease.Fence}
			now := time.Now().UnixMilli()
			if err := model.RefreshQualityPolicies(ctx, fence, now); err != nil {
				return err
			}
			// Drain bursts without an unbounded worker pass. Keep the final
			// two seconds available for simulations when starting another page.
			deadline, _ := ctx.Deadline()
			var settlementErr error
			for range 4 {
				more, err := model.RunQualitySettlementPage(ctx, fence, now)
				if errors.Is(err, model.ErrMembershipRecoveryFenceLost) || ctx.Err() != nil {
					return errors.Join(err, ctx.Err())
				}
				if err != nil {
					settlementErr = err
					break
				}
				if !more || time.Until(deadline) <= 2*time.Second {
					break
				}
			}
			return errors.Join(settlementErr, model.RunQualitySimulation(ctx, fence))
		},
	}
}

func QualitySession(ctx context.Context, userID int) (model.QualityReader, error) {
	group, err := model.GetUserGroup(userID, true)
	if err != nil {
		return model.QualityReader{}, err
	}
	return model.QualityReader{DB: model.DB.WithContext(ctx), UserID: userID, Visible: GetUserUsableGroups(group)}, nil
}

package service

import (
	"context"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/model"
)

func QualityWorker(workerID string) BackgroundJob {
	return qualityLeaderJob("quality-settlement", workerID, 12*time.Second, runQualitySettlement)
}

// A full-day read may outlive a settlement tick. Give it its own leader-only
// loop, so it neither starves scheduled credits nor retries on a tiny residual
// deadline. The runner cancels both jobs on lease loss.
func QualitySimulationWorker(workerID string) BackgroundJob {
	return qualityLeaderJob("quality-simulation", workerID, 2*time.Minute, model.RunQualitySimulation)
}

func qualityLeaderJob(name, workerID string, timeout time.Duration, run func(context.Context, model.MembershipRecoveryLeaderFence) error) BackgroundJob {
	return BackgroundJob{
		Name: name, Interval: 15 * time.Second, RunOnStart: true, WritesData: true, RequiresLeaderLease: true,
		Run: func(ctx context.Context) error {
			if !model.QualityReady() {
				return nil
			}
			ctx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()
			lease, err := NewKKAILeaderLeaseStore(model.DB, ImageWorkerLeaderLeaseName).Current(ctx)
			if err != nil {
				return err
			}
			if lease.Holder != workerID || lease.Fence <= 0 {
				return model.ErrMembershipRecoveryFenceLost
			}
			return run(ctx, model.MembershipRecoveryLeaderFence{Name: lease.LeaseName, Holder: workerID, Fence: lease.Fence})
		},
	}
}

func runQualitySettlement(ctx context.Context, fence model.MembershipRecoveryLeaderFence) error {
	now := time.Now().UnixMilli()
	if err := model.RefreshQualityPolicies(ctx, fence, now); err != nil {
		return err
	}
	deadline, _ := ctx.Deadline()
	for range 4 {
		more, err := model.RunQualitySettlementPage(ctx, fence, now)
		if err != nil || ctx.Err() != nil {
			return errors.Join(err, ctx.Err())
		}
		if !more || time.Until(deadline) <= 2*time.Second {
			break
		}
	}
	return nil
}

func QualitySession(ctx context.Context, userID int) (model.QualityReader, error) {
	group, err := model.GetUserGroup(userID, true)
	if err != nil {
		return model.QualityReader{}, err
	}
	return model.QualityReader{DB: model.DB.WithContext(ctx), UserID: userID, Visible: GetUserUsableGroups(group)}, nil
}

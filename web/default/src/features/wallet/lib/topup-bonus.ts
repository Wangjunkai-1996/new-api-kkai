import type { TopupInfo } from '../types'

export function getBonusBps(
  amount: number,
  bonus: TopupInfo['alipay_topup_bonus']
): number {
  if (bonus?.status !== 'active') return 0
  if (bonus.tier_selection !== 'threshold') return bonus.tiers_bps[amount] ?? 0

  let bestThreshold = 0
  let rate = 0
  for (const [key, bps] of Object.entries(bonus.tiers_bps)) {
    const threshold = Number(key)
    if (threshold > bestThreshold && threshold <= amount) {
      bestThreshold = threshold
      rate = bps
    }
  }
  return rate
}

/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { useQueryClient } from '@tanstack/react-query'
import { useLayoutEffect, useState } from 'react'

import { useQualityIdentity, useReceipt } from './api'
import { canSettle, type OverviewCard } from './overview-state'
import type { Statement } from './schema'

type Presentation = {
  card: OverviewCard
  version: string
  artwork: string
  motion: 'entry' | 'settling' | 'static'
}

function versionOf(card: OverviewCard) {
  if (card.kind === 'paid') {
    return `paid/${card.receipt.id}/${card.receipt.revision}`
  }
  if (card.kind === 'pending') return `pending/${card.pending.statement_id}`
  return card.kind
}

// Preserve the same shield node only for a verified pending → credited transition.
// The extra read is limited to this handoff. A failed proof still permits the
// independently verified receipt to enter as a new card.
export function useOverviewTransition(target: OverviewCard, reduced: boolean) {
  const client = useQueryClient()
  const identity = useQualityIdentity()
  const version = versionOf(target)
  const [presented, setPresented] = useState<Presentation>(() => ({
    card: target,
    version,
    artwork: version,
    motion:
      reduced ||
      client.getQueryData(['kkai', 'quality-animation', identity, version])
        ? 'static'
        : 'entry',
  }))
  const previous = presented.card
  const verify =
    previous.kind === 'pending' &&
    target.kind === 'paid' &&
    previous.pending.statement_id === target.receipt.statement_id &&
    target.receipt.credited_count >= previous.pending.pending_count &&
    BigInt(target.receipt.credited_quota) >=
      BigInt(previous.pending.pending_quota)
  const statementId =
    verify && previous.kind === 'pending' ? previous.pending.statement_id : ''
  const proof = useReceipt<Statement>(
    `statements/${encodeURIComponent(statementId)}`,
    undefined,
    verify && !reduced
  )
  const verifying = verify && !reduced && proof.isFetching
  const syncing = target.kind === 'syncing' || verifying
  if (reduced && presented.motion !== 'static') {
    setPresented({ ...presented, motion: 'static' })
  } else if (
    previous.kind === 'pending' &&
    target.kind === 'pending' &&
    presented.version === version &&
    previous.pending !== target.pending
  ) {
    setPresented({ ...presented, card: target })
  } else if (!syncing && presented.version !== version) {
    const settling =
      previous.kind === 'pending' &&
      target.kind === 'paid' &&
      proof.isSuccess &&
      canSettle(previous.pending, target.receipt, proof.data)
    const seen = client.getQueryData([
      'kkai',
      'quality-animation',
      identity,
      version,
    ])
    let motion: Presentation['motion'] = settling ? 'settling' : 'entry'
    if (seen || reduced) motion = 'static'
    setPresented({
      card: target,
      version,
      motion,
      artwork: settling ? presented.artwork : version,
    })
  }
  useLayoutEffect(() => {
    if (presented.card.kind === 'syncing') return
    client.setQueryData(
      ['kkai', 'quality-animation', identity, presented.version],
      true
    )
  }, [client, identity, presented.card.kind, presented.version])
  return { ...presented, card: syncing ? presented.card : target, syncing }
}

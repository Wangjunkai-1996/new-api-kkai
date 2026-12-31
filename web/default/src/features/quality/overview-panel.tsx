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
import { useQuery } from '@tanstack/react-query'
import axios from 'axios'
import {
  lazy,
  Suspense,
  useEffect,
  useId,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from 'react'
import { useTranslation } from 'react-i18next'

import { Skeleton } from '@/components/ui/skeleton'
import { groupStatusQueryOptions } from '@/features/group-status/api'
import { useIsSidebarModuleVisible } from '@/hooks/use-sidebar-config'

import { useReadNotice, useReceipt } from './api'
import { beijing } from './format'
import { OverviewRules } from './overview-actions'
import { ReceiptHero } from './overview-hero'
import {
  detectionWindow,
  selectOverviewCard,
  type DetectionWindow,
  type RecentConfirmation,
} from './overview-state'
import {
  AcknowledgedBar,
  ProtectionSummary,
  StatementLink,
} from './overview-summary'
import { useOverviewTransition } from './overview-transition'
import { useReceiptPreferences } from './receipt-preferences'
import { ReceiptQueryError } from './receipt-query-state'
import type {
  Notice,
  Overview,
  OverviewPending,
  OverviewReceipt,
  Page,
  ReceiptNotice,
} from './schema'

import './overview.css'

const ReceiptRows = lazy(() =>
  import('./receipt-rows').then((m) => ({ default: m.ReceiptRows }))
)

type Details =
  | { mode: 'notification'; notice: ReceiptNotice; summary?: OverviewReceipt }
  | { mode: 'pending'; pending: OverviewPending }
type PanelProps = {
  onRulesChange: (open: boolean) => void
  rulesOpen: boolean
  logsVisible: boolean
}

export function OverviewPanel(props: PanelProps) {
  const { t } = useTranslation()
  const overview = useReceipt<Overview>('overview')
  const notifications = useReceipt<Page<Notice>>('notifications', {
    p: 1,
    page_size: 10,
  })
  const groupsVisible = useIsSidebarModuleVisible('/group-status')
  const groups = useQuery({
    ...groupStatusQueryOptions('1h'),
    enabled: groupsVisible,
    refetchInterval: 60_000,
    retry: false,
    meta: { errorToast: false },
  })
  const detection = useMemo(
    () =>
      groups.data && !groups.isError && !groups.isPaused
        ? detectionWindow(groups.data)
        : undefined,
    [groups.data, groups.isError, groups.isPaused]
  )
  const failed = [overview, notifications].find(
    (query) => query.isError || query.isPaused
  )
  const retry = () => {
    void overview.refetch()
    void notifications.refetch()
  }
  let panel = (
    <Skeleton
      className='h-64 w-full rounded-2xl'
      aria-label={t('Loading…')}
      role='status'
    />
  )
  if (failed) {
    panel = (
      <section className='qo-panel qo-feedback'>
        <ReceiptQueryError error={failed.error} retry={retry} />
        {props.logsVisible && <StatementLink />}
      </section>
    )
  } else if (overview.data && notifications.data) {
    panel = (
      <OverviewContent
        overview={overview.data}
        notifications={notifications.data}
        detection={overview.data.coverage_active ? detection : undefined}
        logsVisible={props.logsVisible}
        groupsVisible={groupsVisible}
        retry={retry}
        onRules={() => props.onRulesChange(true)}
      />
    )
  }
  return (
    <>
      {panel}
      <OverviewRules
        overview={overview.isSuccess ? overview.data : undefined}
        open={props.rulesOpen}
        onOpenChange={props.onRulesChange}
        groupsVisible={groupsVisible}
      />
    </>
  )
}

// A notification and its overview finish independently. Keep the card in
// place during a normal round trip without flashing a temporary banner.
function SyncStatus({
  retry,
  immediate,
}: {
  retry: () => void
  immediate: boolean
}) {
  const { t } = useTranslation()
  const [visible, setVisible] = useState(immediate)
  useEffect(() => {
    if (visible) return
    const timeout = window.setTimeout(() => setVisible(true), 350)
    return () => window.clearTimeout(timeout)
  }, [visible])
  if (!visible) return null
  return (
    <div role='status' className='qo-feedback'>
      {t('Checking for refund updates…')}
      <button type='button' className='qo-link' onClick={retry}>
        {t('Refresh')}
      </button>
    </div>
  )
}

function OverviewContent(props: {
  overview: Overview
  notifications: Page<Notice>
  detection?: DetectionWindow
  groupsVisible: boolean
  logsVisible: boolean
  retry: () => void
  onRules: () => void
}) {
  const { t } = useTranslation()
  const { reduceMotion } = useReceiptPreferences()
  const detailsId = useId()
  const detailsRef = useRef<HTMLDivElement>(null)
  const featureRef = useRef<HTMLDivElement>(null)
  const beforeAck = useRef<number | null>(null)
  const [confirmed, setConfirmed] = useState<RecentConfirmation>()
  const [opened, setOpened] = useState<Details>()
  const [evidence, setEvidence] = useState(false)
  const [showRows, setShowRows] = useState(false)
  const read = useReadNotice()
  const primary = selectOverviewCard(
    props.overview,
    props.notifications,
    confirmed
  )
  const { card, syncing, artwork, motion } = useOverviewTransition(
    primary,
    reduceMotion
  )
  const previous =
    card.kind === 'pending' || card.kind === 'compact'
      ? card.previous
      : undefined
  const paid = card.kind === 'paid' ? card.receipt : undefined
  const pending = props.overview.pending
  const notice = paid ?? previous?.notice
  const showingCurrent =
    !!opened &&
    ((opened.mode === 'notification' &&
      notice?.id === opened.notice.id &&
      notice.revision === opened.notice.revision) ||
      (opened.mode === 'pending' &&
        pending?.statement_id === opened.pending.statement_id &&
        pending.pending_count === opened.pending.pending_count &&
        pending.pending_quota === opened.pending.pending_quota))
  const expanded = !!opened && showRows
  const updated = expanded && !showingCurrent && !syncing
  const showingPrimary =
    expanded &&
    showingCurrent &&
    opened?.mode === (paid ? 'notification' : 'pending')

  function open(details: Details, inspect = false) {
    setEvidence(inspect)
    setOpened(details)
    setShowRows(true)
  }
  function collapse() {
    setShowRows(false)
    if (reduceMotion) setOpened(undefined)
  }
  function toggle() {
    if (showingPrimary) return collapse()
    if (paid) open({ mode: 'notification', notice: paid, summary: paid })
    else if (card.kind === 'pending') {
      open({ mode: 'pending', pending: card.pending })
    }
  }
  function confirm() {
    if (!paid || read.isPending || syncing || updated) return
    const previousHeight =
      (featureRef.current?.offsetHeight ?? 0) +
      (showingPrimary ? (detailsRef.current?.offsetHeight ?? 0) : 0)
    read.mutate(
      { id: paid.id, revision: paid.revision },
      {
        onSuccess: () => {
          beforeAck.current = previousHeight
          setConfirmed({
            receipt: paid,
            day: beijing(props.overview.as_of_ms).slice(0, 10),
          })
          setOpened((current) =>
            current?.mode === 'notification' &&
            current.notice.id === paid.id &&
            current.notice.revision === paid.revision
              ? undefined
              : current
          )
        },
        onError: (error) => {
          if (axios.isAxiosError(error) && error.response?.status === 409) {
            setOpened((current) =>
              current?.mode === 'notification' &&
              current.notice.id === paid.id &&
              current.notice.revision === paid.revision
                ? undefined
                : current
            )
          }
        },
      }
    )
  }
  useEffect(() => {
    if (!opened || expanded) return
    const id = window.setTimeout(
      () => setOpened(undefined),
      reduceMotion ? 0 : 360
    )
    return () => window.clearTimeout(id)
  }, [expanded, opened, reduceMotion])
  useLayoutEffect(() => {
    const node = detailsRef.current
    if (!node || !expanded) return
    if (evidence) node.focus({ preventScroll: true })
    if (evidence || window.matchMedia('(max-width: 779px)').matches) {
      node.scrollIntoView?.({
        behavior: reduceMotion ? 'instant' : 'smooth',
        block: 'start',
      })
    }
  }, [expanded, evidence, reduceMotion, opened])
  const previousId = previous?.notice.id
  const previousRevision = previous?.notice.revision
  useLayoutEffect(() => {
    const node = featureRef.current
    if (!node || beforeAck.current === null) return
    // The two refetches can commit on either side of the mutation callback.
    // Wait for the matching button to mount before consuming the measurement.
    if (!confirmed || syncing) return
    if (
      previousId !== confirmed.receipt.id ||
      previousRevision !== confirmed.receipt.revision
    ) {
      if (
        paid &&
        (paid.id !== confirmed.receipt.id ||
          paid.revision !== confirmed.receipt.revision)
      ) {
        beforeAck.current = null
      }
      return
    }
    const button =
      node.parentElement?.querySelector<HTMLElement>('.qo-ack button')
    if (!button) return
    const height = beforeAck.current
    beforeAck.current = null
    button.focus({ preventScroll: true })
    if (reduceMotion) return
    const animation = node.animate?.(
      [
        { height: `${height}px`, opacity: 0.65 },
        { height: `${node.offsetHeight}px`, opacity: 1 },
      ],
      { duration: 380, easing: 'cubic-bezier(.16,1,.3,1)' }
    )
    return () => animation?.cancel()
  }, [confirmed, previousId, previousRevision, reduceMotion, syncing, paid])

  if (card.kind === 'hidden') return null
  const compact = card.kind === 'compact' || card.kind === 'history'
  const previousProps = {
    expanded: expanded && showingCurrent && opened?.mode === 'notification',
    detailsId,
    onReopen: () => {
      if (!previous) return
      if (expanded && showingCurrent && opened?.mode === 'notification') {
        return collapse()
      }
      open({ mode: 'notification', ...previous })
    },
  }
  return (
    <div className='qo-overview' data-reduced={reduceMotion}>
      {syncing && (
        <SyncStatus retry={props.retry} immediate={card.kind === 'syncing'} />
      )}
      <div className='qo-feature' data-compact={compact} ref={featureRef}>
        {(card.kind === 'watch' ||
          card.kind === 'paid' ||
          card.kind === 'pending') && (
          <ReceiptHero
            key={artwork}
            card={card}
            overview={props.overview}
            motion={reduceMotion ? 'static' : motion}
            detailsId={detailsId}
            groupsVisible={props.groupsVisible}
            confirming={read.isPending || syncing || updated}
            expanded={showingPrimary}
            onExpand={toggle}
            onRules={props.onRules}
            onConfirm={confirm}
            onEvidence={() => {
              if (card.kind === 'pending') {
                open({ mode: 'pending', pending: card.pending }, true)
              }
            }}
          />
        )}
        {card.kind !== 'syncing' && (
          <ProtectionSummary
            overview={props.overview}
            detection={props.detection}
            logsVisible={props.logsVisible}
            groupsVisible={props.groupsVisible}
            compact={compact}
            previous={previous}
            {...previousProps}
          />
        )}
      </div>
      {!compact && previous && (
        <AcknowledgedBar previous={previous} {...previousProps} />
      )}
      {(props.overview.review_count > 0 || (paid && pending)) && (
        <div className='qo-feedback'>
          {paid && pending && (
            <button
              className='qo-link'
              type='button'
              aria-controls={detailsId}
              aria-expanded={expanded && opened?.mode === 'pending'}
              onClick={() => {
                if (expanded && opened?.mode === 'pending') collapse()
                else open({ mode: 'pending', pending })
              }}
            >
              {t('{{count}} pending settlement', {
                count: pending.pending_count,
              })}
            </button>
          )}
          {props.overview.review_count > 0 && (
            <span>
              {t('{{count}} under review', {
                count: props.overview.review_count,
              })}
            </span>
          )}
          {props.logsVisible && <StatementLink />}
        </div>
      )}
      {read.isError && (
        <ReceiptQueryError
          error={read.error}
          retry={() => {
            read.reset()
            props.retry()
          }}
        />
      )}
      {updated && (
        <div role='status' className='qo-feedback'>
          {t('Refund details have changed.')}
          <button
            type='button'
            className='qo-link'
            onClick={() => {
              collapse()
              props.retry()
            }}
          >
            {t('Refresh')}
          </button>
        </div>
      )}
      <div
        id={detailsId}
        ref={detailsRef}
        className='qo-fold'
        data-expanded={expanded}
        inert={!expanded}
        tabIndex={-1}
        aria-label={t('GPT refund details')}
        role='region'
      >
        <div>
          {opened && (
            <div className='qo-details'>
              {opened.mode === 'pending' && (
                <div className='qo-feedback'>
                  {evidence && (
                    <span role='status'>
                      {t('Select a request to check the degradation period.')}
                    </span>
                  )}
                  {props.logsVisible && (
                    <StatementLink statementId={opened.pending.statement_id} />
                  )}
                </div>
              )}
              <Suspense
                fallback={
                  <Skeleton
                    className='h-28'
                    role='status'
                    aria-label={t('Loading…')}
                  />
                }
              >
                <ReceiptRows
                  {...opened}
                  onConflict={collapse}
                  paused={props.overview.settlement_paused}
                  asOf={props.overview.as_of_ms}
                />
              </Suspense>
            </div>
          )}
        </div>
      </div>
    </div>
  )
}

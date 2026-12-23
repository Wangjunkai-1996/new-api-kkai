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
import { useQueryClient, useMutation } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import {
  ArrowUpRight,
  Files,
  ListOrdered,
  Plus,
  SlidersHorizontal,
  RotateCcw,
  Eye,
} from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

import {
  adminPath,
  academyError,
  academyQuery,
  coverURL,
  matches,
  useAcademy,
  type Article,
  type Catalog,
  type Settings,
} from './api'
import { AcademySearch, ArticleLink, Failure, Modal } from './common'
import { Editor } from './editor'
import { SettingsDialog } from './settings'

type Action = 'trash' | 'offline' | 'relist' | 'restore'
type View = Article['status'] | 'all' | 'featured'

function canChange(item: Article, action: Action) {
  switch (action) {
    case 'offline':
      return item.status === 'live'
    case 'relist':
      return item.status === 'offline'
    case 'trash':
      return item.status !== 'trash'
    case 'restore':
      return item.status === 'trash'
  }
}

function matchesView(a: Article, view: View, c: Catalog) {
  if (a.status === 'trash') return view === 'trash'
  if (view === 'all') return true
  if (view === 'draft') return a.hasDraft
  if (view === 'featured') return c.picks.includes(a.id)
  return a.status === view
}

export function AcademyAdmin(props: { edit?: number; preview?: boolean }) {
  const { t } = useTranslation()
  const index = useAcademy<Catalog>(true)
  const client = useQueryClient()
  const [dialog, setDialog] = useState<'taxonomy' | 'picks'>()
  const settings = useMutation({
    mutationFn: async (value: Settings) => {
      const res = await api.put(`${adminPath}/settings`, value, {
        skipErrorHandler: true,
      })
      requireServerSuccess(res.data)
    },
    onSuccess: async () => {
      await client.invalidateQueries({ queryKey: academyQuery })
      setDialog(undefined)
      toast.success(t('Saved'))
    },
    onError: (error) => {
      if (!dialog) {
        toast.error(academyError(error))
        settings.reset()
      }
    },
  })
  if (index.isPending) return <p role='status'>{t('Loading...')}</p>
  if (!index.data) return <Failure error={index.error} retry={index.refetch} />
  const c = index.data
  return (
    <div className='admin-shell'>
      <title>{t('Academy management')}</title>
      <nav className='admin-rail' aria-label={t('Academy management')}>
        <div className='admin-rail-label'>{t('Academy management')}</div>
        <Link
          to='/academy-admin'
          search={{}}
          className={`admin-nav-btn${props.edit === undefined ? ' active' : ''}`}
        >
          <Files />
          {t('Articles')}
        </Link>
        <Link
          to='/academy-admin'
          search={{ edit: 0 }}
          className={`admin-nav-btn${props.edit === 0 ? ' active' : ''}`}
        >
          <Plus />
          {t('New article')}
        </Link>
        <button
          type='button'
          className='admin-nav-btn'
          onClick={() => {
            settings.reset()
            setDialog('picks')
          }}
        >
          <ListOrdered />
          {t('Pinned order')}
        </button>
        <button
          type='button'
          className='admin-nav-btn'
          onClick={() => setDialog('taxonomy')}
        >
          <SlidersHorizontal />
          {t('Categories and collections')}
        </button>
        <Link to='/academy' className='admin-nav-btn'>
          <ArrowUpRight />
          {t('AI Academy')}
        </Link>
      </nav>
      <section className='admin-main'>
        {props.edit === undefined ? (
          <ArticleTable
            catalog={c}
            saving={settings.isPending}
            sort={() => setDialog('picks')}
            onSettings={settings.mutate}
          />
        ) : (
          <Editor
            key={props.edit}
            id={props.edit}
            preview={props.preview}
            catalog={c}
            taxonomy={() => setDialog('taxonomy')}
          />
        )}
      </section>
      {dialog && (
        <SettingsDialog
          catalog={c}
          error={settings.error ? academyError(settings.error) : undefined}
          pins={dialog === 'picks'}
          pending={settings.isPending}
          save={settings.mutate}
          close={() => {
            if (!settings.isPending) {
              settings.reset()
              setDialog(undefined)
            }
          }}
        />
      )}
    </div>
  )
}

function ArticleTable(props: {
  catalog: Catalog
  saving: boolean
  sort: () => void
  onSettings: (s: Settings) => void
}) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const c = props.catalog
  const [view, setView] = useState<View>('all')
  const [q, setQ] = useState('')
  const [kind, setKind] = useState('')
  const [category, setCategory] = useState('')
  const [series, setSeries] = useState('')
  const [selected, setSelected] = useState<number[]>([])
  const [confirm, setConfirm] = useState<{
    action: Action
    items: Article[]
    revision: number
  }>()
  const views = {
    all: t('All'),
    live: t('Published'),
    draft: t('Draft'),
    offline: t('Unpublished'),
    featured: t('Pinned'),
    trash: t('Trash'),
  }
  const labels = {
    relist: t('Relist'),
    offline: t('Unpublish'),
    trash: t('Move to trash'),
    restore: t('Restore'),
  }
  const actions: Action[] =
    view === 'trash' ? ['restore'] : ['relist', 'offline', 'trash']
  // The drafts tab previews pending edits. Publishing actions refer to the current live version.
  const listed = (a: Article) =>
    view !== 'draft' && a.status === 'live' && a.published ? a.published : a
  const rows = c.articles
    .filter((a) => {
      const content = listed(a)
      return (
        matchesView(a, view, c) &&
        (!kind || content.kind === kind) &&
        (!category || content.category === category) &&
        (!series || content.series === series) &&
        (matches(content, c, q) || (content !== a && matches(a, c, q)))
      )
    })
    .sort((a, b) =>
      view === 'featured'
        ? c.picks.indexOf(a.id) - c.picks.indexOf(b.id)
        : b.date - a.date || b.id - a.id
    )
  const marked = rows.filter((item) => selected.includes(item.id))
  const affected =
    confirm?.items.filter((a) => canChange(a, confirm.action)) ?? []
  const skipped =
    confirm?.items.filter((a) => !canChange(a, confirm.action)) ?? []
  const change = useMutation({
    mutationFn: async () => {
      const response = await api.post(
        `${adminPath}/status`,
        {
          ids: affected.map((a) => a.id),
          action: confirm?.action,
          revision: confirm?.revision,
        },
        { skipErrorHandler: true }
      )
      requireServerSuccess(response.data)
    },
    onSuccess: async () => {
      setSelected([])
      setConfirm(undefined)
      await client.invalidateQueries({ queryKey: academyQuery })
      toast.success(t('Saved'))
    },
  })
  const close = () => {
    if (!change.isPending) {
      change.reset()
      setConfirm(undefined)
    }
  }
  return (
    <>
      <header className='admin-head'>
        <div>
          <h1>{t('Manage guides and news')}</h1>
          <p>
            {t(
              'Save Markdown drafts privately, publish updates, and arrange featured articles.'
            )}
          </p>
        </div>
        <div className='ac-row'>
          <button type='button' className='btn' onClick={props.sort}>
            <ListOrdered />
            {t('Pinned order')} ({c.picks.length})
          </button>
          <Link
            className='btn primary'
            to='/academy-admin'
            search={{ edit: 0 }}
          >
            <Plus />
            {t('New article')}
          </Link>
        </div>
      </header>
      <div className='seg-tabs'>
        {(Object.keys(views) as View[]).map((v) => (
          <button
            type='button'
            key={v}
            className={`seg-tab${v === view ? ' active' : ''}`}
            aria-pressed={v === view}
            onClick={() => {
              setView(v)
              setSelected([])
            }}
          >
            {views[v]}
            <span className='seg-count'>
              {c.articles.filter((a) => matchesView(a, v, c)).length}
            </span>
          </button>
        ))}
      </div>
      <div className='admin-filters' onChange={() => setSelected([])}>
        <AcademySearch admin value={q} change={setQ} />
        <select
          className='field-select'
          aria-label={t('Type')}
          value={kind}
          onChange={(e) => setKind(e.target.value)}
        >
          <option value=''>{t('All types')}</option>
          <option value='guide'>{t('Guides')}</option>
          <option value='news'>{t('Platform news')}</option>
        </select>
        <select
          className='field-select'
          aria-label={t('Category')}
          value={category}
          onChange={(e) => setCategory(e.target.value)}
        >
          <option value=''>{t('All categories')}</option>
          {c.categories.map((x) => (
            <option key={x.id} value={x.id}>
              {x.name}
            </option>
          ))}
        </select>
        <select
          className='field-select'
          aria-label={t('Collections')}
          value={series}
          onChange={(e) => setSeries(e.target.value)}
        >
          <option value=''>{t('Collections')}</option>
          {c.series.map((x) => (
            <option key={x.id} value={x.id}>
              {x.name}
            </option>
          ))}
        </select>
        {(q || kind || category || series) && (
          <button
            type='button'
            className='btn sm ghost'
            onClick={() => {
              setQ('')
              setKind('')
              setCategory('')
              setSeries('')
              setSelected([])
            }}
          >
            <RotateCcw />
            {t('Reset filters')}
          </button>
        )}
      </div>
      {marked.length > 0 && (
        <div className='bulk-strip'>
          <strong>
            {t('Selected')} · {marked.length}
          </strong>
          <div className='ac-row'>
            {actions.map((action) => (
              <button
                type='button'
                key={action}
                className='btn sm'
                onClick={() =>
                  setConfirm({ action, items: marked, revision: c.revision })
                }
              >
                {labels[action]}
              </button>
            ))}
            <button
              type='button'
              className='btn sm ghost'
              onClick={() => setSelected([])}
            >
              {t('Cancel')}
            </button>
          </div>
        </div>
      )}
      {!rows.length ? (
        <div className='empty-box'>{t('No results found')}</div>
      ) : (
        <div className='table-card'>
          <table className='admin-table'>
            <thead>
              <tr>
                <th>
                  <input
                    type='checkbox'
                    aria-label={t('Select all')}
                    checked={marked.length === Math.min(rows.length, 100)}
                    onChange={(e) =>
                      setSelected(
                        e.target.checked
                          ? rows.slice(0, 100).map((a) => a.id)
                          : []
                      )
                    }
                  />
                  <span className='ac-select-all'>{t('Select all')}</span>
                </th>
                {[
                  `${t('Title')} / ${t('Collections')}`,
                  `${t('Category')} / ${t('Platform')}`,
                  t('Status'),
                  t('Pinned'),
                  t('Updated at'),
                  t('Actions'),
                ].map((label) => (
                  <th key={label}>{label}</th>
                ))}
              </tr>
            </thead>
            <tbody>
              {rows.map((a) => {
                const pinned = c.picks.includes(a.id)
                const content = listed(a)
                const title = content.title || t('Untitled')
                const checked = selected.includes(a.id)
                return (
                  <tr key={a.id} className={checked ? 'row-selected' : ''}>
                    <td>
                      <input
                        type='checkbox'
                        aria-label={title}
                        checked={checked}
                        disabled={!checked && marked.length >= 100}
                        onChange={() =>
                          setSelected(
                            checked
                              ? selected.filter((id) => id !== a.id)
                              : [...selected, a.id]
                          )
                        }
                      />
                    </td>
                    <td>
                      <div className='tbl-title-cell'>
                        <img
                          className='tbl-thumb'
                          src={coverURL(content.cover)}
                          alt=''
                        />
                        <div>
                          {a.status === 'live' && view !== 'draft' && (
                            <ArticleLink item={a}>
                              <strong>{title}</strong>
                            </ArticleLink>
                          )}
                          {(a.status !== 'live' || view === 'draft') &&
                            a.status !== 'trash' && (
                              <Link
                                to='/academy-admin'
                                search={{ edit: a.id, preview: true }}
                              >
                                <strong>{title}</strong>
                              </Link>
                            )}
                          {a.status === 'trash' && <strong>{title}</strong>}
                          {content !== a && a.title !== title && (
                            <p>
                              {t('Draft')} · {a.title || t('Untitled')}
                            </p>
                          )}
                          <p>
                            {c.series.find((x) => x.id === content.series)
                              ?.name || t('Standalone article')}
                            {content.files.length > 0 && (
                              <>
                                {' '}
                                · {t('Attachments')} {content.files.length}
                              </>
                            )}
                          </p>
                        </div>
                      </div>
                    </td>
                    <td className='admin-category'>
                      <strong>
                        {
                          c.categories.find((x) => x.id === content.category)
                            ?.name
                        }
                      </strong>
                      <p>{content.platforms || content.vendor}</p>
                    </td>
                    <td>
                      <span
                        className={`badge${a.status === 'live' ? ' fresh' : ''}`}
                      >
                        {views[a.status]}
                      </span>
                      {a.status !== 'draft' && a.hasDraft && (
                        <span className='badge'>{t('Draft')}</span>
                      )}
                    </td>
                    <td>
                      {a.status === 'live' && (
                        <button
                          type='button'
                          className='switch-btn'
                          role='switch'
                          aria-checked={pinned}
                          aria-label={`${t('Pinned')} ${title}`}
                          disabled={
                            props.saving || (!pinned && c.picks.length >= 12)
                          }
                          onClick={() =>
                            props.onSettings({
                              categories: c.categories,
                              series: c.series,
                              revision: c.revision,
                              picks: pinned
                                ? c.picks.filter((id) => id !== a.id)
                                : [...c.picks, a.id],
                            })
                          }
                        />
                      )}
                    </td>
                    <td className='mono'>
                      {new Date(a.date * 1000).toLocaleDateString()}
                    </td>
                    <td>
                      <div className='ac-row'>
                        {a.status !== 'trash' && (
                          <Link
                            className='btn sm ghost'
                            to='/academy-admin'
                            search={{ edit: a.id }}
                          >
                            {t('Edit')}
                          </Link>
                        )}
                        {a.status !== 'trash' &&
                          (a.hasDraft || a.status === 'offline') && (
                            <Link
                              to='/academy-admin'
                              search={{ edit: a.id, preview: true }}
                              className='btn sm ghost'
                            >
                              <Eye />
                              {t('Preview')}
                            </Link>
                          )}
                        {actions
                          .filter((action) => canChange(a, action))
                          .map((action) => (
                            <button
                              type='button'
                              key={action}
                              className={`btn sm ${
                                action === 'trash' ? 'danger' : 'ghost'
                              }`}
                              onClick={() =>
                                setConfirm({
                                  action,
                                  items: [a],
                                  revision: c.revision,
                                })
                              }
                            >
                              {labels[action]}
                            </button>
                          ))}
                      </div>
                    </td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        </div>
      )}
      {confirm && (
        <Modal title={labels[confirm.action]} close={close}>
          <div className='modal-body'>
            <strong>
              {t('Will apply')} ({affected.length})
            </strong>
            <p>
              {affected
                .map((a) => listed(a).title || t('Untitled'))
                .join(' · ')}
            </p>
            <strong>
              {t('Skipped due to status')} ({skipped.length})
            </strong>
            <p>
              {skipped.map((a) => listed(a).title || t('Untitled')).join(' · ')}
            </p>
            {change.error && (
              <p role='alert' className='ac-error'>
                {academyError(change.error)}
              </p>
            )}
            {confirm.action === 'relist' && (
              <p>{t('Only the last published version will be restored.')}</p>
            )}
          </div>
          <footer className='modal-foot'>
            <button
              type='button'
              className='btn'
              disabled={change.isPending}
              onClick={close}
            >
              {t('Cancel')}
            </button>
            <button
              type='button'
              className={
                confirm.action === 'trash' ? 'btn danger-solid' : 'btn primary'
              }
              disabled={!affected.length || change.isPending}
              onClick={() => change.mutate()}
            >
              {labels[confirm.action]}
            </button>
          </footer>
        </Modal>
      )}
    </>
  )
}

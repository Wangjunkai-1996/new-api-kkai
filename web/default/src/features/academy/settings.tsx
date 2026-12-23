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
import { Link } from '@tanstack/react-router'
import { ArrowDown, ArrowUp, GripVertical, Trash2 } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import {
  covers,
  coverURL,
  type Catalog,
  type Settings,
  type Topic,
} from './api'
import { Modal } from './common'

export function CoverPicker(props: {
  value: string
  change: (key: string) => void
}) {
  const { t } = useTranslation()
  const labels = {
    clash: t('Network'),
    account: t('Account'),
    client: t('Client'),
    troubleshoot: t('Troubleshooting'),
    prompt: t('Prompt'),
    news: t('Platform news'),
  }
  return (
    <div className='cover-picker-grid' role='group' aria-label={t('Cover')}>
      {covers.map((key) => (
        <button
          key={key}
          type='button'
          title={labels[key]}
          className={`cover-opt${props.value === key ? ' selected' : ''}`}
          aria-pressed={props.value === key}
          onClick={() => props.change(key)}
        >
          <img src={coverURL(key)} alt={labels[key]} />
        </button>
      ))}
    </div>
  )
}

function OrderControls(props: {
  i: number
  length: number
  move: (from: number, to: number) => void
}) {
  const { t } = useTranslation()
  return (
    <div className='ac-row'>
      <button
        type='button'
        className='btn sm icon-only'
        aria-label={t('Move up')}
        disabled={!props.i}
        onClick={() => props.move(props.i, props.i - 1)}
      >
        <ArrowUp />
      </button>
      <button
        type='button'
        className='btn sm icon-only'
        aria-label={t('Move down')}
        disabled={props.i === props.length - 1}
        onClick={() => props.move(props.i, props.i + 1)}
      >
        <ArrowDown />
      </button>
    </div>
  )
}
function moved<T>(list: T[], from: number, to: number) {
  const next = [...list]
  next.splice(to, 0, ...next.splice(from, 1))
  return next
}

export function SettingsDialog(props: {
  catalog: Catalog
  error?: string
  pins: boolean
  pending: boolean
  save: (s: Settings) => void
  close: () => void
}) {
  const { t } = useTranslation()
  const [data, set] = useState<Settings>(() => ({
    revision: props.catalog.revision,
    picks: props.catalog.picks,
    series: props.catalog.series,
    categories: props.catalog.categories,
  }))
  const [type, setType] = useState<'categories' | 'series'>('categories')
  const [drag, setDrag] = useState<number>()
  const [over, setOver] = useState<number>()
  const list = data[type]
  const change = (id: string, patch: Partial<Topic>) =>
    set({
      ...data,
      [type]: list.map((x) => (x.id === id ? { ...x, ...patch } : x)),
    })
  const move = (from: number, to: number) =>
    set({ ...data, picks: moved(data.picks, from, to) })
  return (
    <Modal
      title={props.pins ? t('Pinned order') : t('Categories and collections')}
      close={props.close}
    >
      <div className='modal-body'>
        {props.pins ? (
          <ol className='reorder-list'>
            {!data.picks.length && (
              <li>{t('Pin published articles in the article list first.')}</li>
            )}
            {data.picks.map((id, i) => {
              const article = props.catalog.articles.find((a) => a.id === id)
              return (
                <li
                  key={id}
                  className={
                    over === i ? 'reorder-item drag-over' : 'reorder-item'
                  }
                  draggable
                  onDragStart={() => setDrag(i)}
                  onDragEnd={() => {
                    setDrag(undefined)
                    setOver(undefined)
                  }}
                  onDragEnter={() => setOver(i)}
                  onDragOver={(e) => e.preventDefault()}
                  onDrop={(e) => {
                    e.preventDefault()
                    if (drag !== undefined) move(drag, i)
                  }}
                >
                  <GripVertical />
                  <span className='ac-grow'>
                    {i + 1} · {article?.published?.title || article?.title}
                  </span>
                  <OrderControls i={i} length={data.picks.length} move={move} />
                </li>
              )
            })}
          </ol>
        ) : (
          <>
            <div className='seg-tabs'>
              {(['categories', 'series'] as const).map((key) => (
                <button
                  type='button'
                  key={key}
                  className={`seg-tab${type === key ? ' active' : ''}`}
                  onClick={() => setType(key)}
                >
                  {key === 'series' ? t('Collections') : t('Categories')}
                </button>
              ))}
            </div>
            {list.map((x, i) => {
              const series = type === 'series'
              const linked = props.catalog.articles.filter((a) =>
                series
                  ? a.series === x.id || a.published?.series === x.id
                  : a.category === x.id || a.published?.category === x.id
              )
              const published = linked.filter(
                (a) =>
                  a.status === 'live' &&
                  (series
                    ? (a.published?.series ?? a.series)
                    : (a.published?.category ?? a.category)) === x.id
              )
              return (
                <div key={x.id} className='ac-topic'>
                  <div className='ac-row'>
                    <input
                      aria-label={t('Name')}
                      placeholder={t('Name')}
                      className='field-input ac-grow'
                      value={x.name}
                      maxLength={60}
                      onChange={(e) => change(x.id, { name: e.target.value })}
                    />
                    <OrderControls
                      i={i}
                      length={list.length}
                      move={(from, to) =>
                        set({ ...data, [type]: moved(list, from, to) })
                      }
                    />
                    <button
                      type='button'
                      className='btn sm icon-only danger'
                      disabled={linked.length > 0}
                      title={
                        linked.length
                          ? t('This category or collection is still in use.')
                          : t('Delete')
                      }
                      aria-label={`${t('Delete')} ${x.name}`}
                      onClick={() =>
                        set({
                          ...data,
                          [type]: list.filter((item) => item.id !== x.id),
                        })
                      }
                    >
                      <Trash2 />
                    </button>
                  </div>
                  <div className='ac-row topic-count'>
                    <span>
                      {t('Published')} {published.length} / {t('All')}{' '}
                      {linked.length}
                    </span>
                    {series && published.length > 0 && (
                      <Link
                        to='/academy/series/$id'
                        params={{ id: x.id }}
                        target='_blank'
                        rel='noopener noreferrer'
                        className='link-more'
                      >
                        {t('View')}
                      </Link>
                    )}
                  </div>
                  {series && (
                    <details>
                      <summary>
                        {t('Description')} · {t('Cover')}
                      </summary>
                      <label className='form-field'>
                        {t('Level')}
                        <input
                          className='field-input'

                          maxLength={24}
                          value={x.level}
                          onChange={(e) =>
                            change(x.id, { level: e.target.value })
                          }
                        />
                      </label>
                      <label className='form-field'>
                        {t('Description')}
                        <textarea
                          maxLength={300}
                          className='field-textarea'

                          value={x.intro}
                          onChange={(e) =>
                            change(x.id, { intro: e.target.value })
                          }
                        />
                      </label>
                      <label className='form-field'>
                        {t('Before you start')}
                        <textarea
                          className='field-textarea'
                          rows={2}

                          value={x.prep ?? ''}
                          maxLength={300}
                          onChange={(e) =>
                            change(x.id, { prep: e.target.value })
                          }
                        />
                      </label>
                      <label className='form-field'>
                        {t('Who this is for')}
                        <textarea
                          className='field-textarea'
                          rows={2}

                          value={x.audience ?? ''}
                          maxLength={300}
                          onChange={(e) =>
                            change(x.id, { audience: e.target.value })
                          }
                        />
                      </label>
                      <CoverPicker
                        value={x.cover}
                        change={(cover) => change(x.id, { cover })}
                      />
                    </details>
                  )}
                </div>
              )
            })}
            <button
              type='button'
              className='btn'
              onClick={() =>
                set({
                  ...data,
                  [type]: [
                    ...list,
                    {
                      id: crypto.randomUUID(),
                      name: '',
                      intro: '',
                      level: '',
                      cover: 'client',
                    },
                  ],
                })
              }
            >
              {t('Add')}
            </button>
          </>
        )}
      </div>
      {props.error && (
        <p className='ac-error' role='alert'>
          {props.error}
        </p>
      )}
      <footer className='modal-foot'>
        <button
          type='button'
          className='btn'
          disabled={props.pending}
          onClick={props.close}
        >
          {t('Cancel')}
        </button>
        <button
          type='button'
          className='btn primary'
          disabled={
            props.pending ||
            [...data.categories, ...data.series].some((x) => !x.name.trim())
          }
          onClick={() => props.save(data)}
        >
          {t('Save')}
        </button>
      </footer>
    </Modal>
  )
}

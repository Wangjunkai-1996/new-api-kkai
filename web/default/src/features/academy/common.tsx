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
import { Bookmark, Clock, X, Share2, Search } from 'lucide-react'
import { useEffect, useRef, useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { useCopyToClipboard } from '@/hooks/use-copy-to-clipboard'

import { academyError, coverURL, type Article, type Catalog } from './api'

export function Failure(props: { error: unknown; retry: () => void }) {
  const { t } = useTranslation()
  return (
    <div role='alert' className='empty-box'>
      <p>{academyError(props.error)}</p>
      <button type='button' className='btn' onClick={props.retry}>
        {t('Retry')}
      </button>
    </div>
  )
}

export function Modal(props: {
  title: string
  close: () => void
  children: ReactNode
  wide?: boolean
}) {
  const dialog = useRef<HTMLDialogElement>(null)
  const { t } = useTranslation()
  useEffect(() => {
    const el = dialog.current
    if (!el) return
    el.showModal()
    return () => el.close()
  }, [])
  return (
    <dialog
      className={props.wide ? 'lightbox' : ''}
      ref={dialog}
      aria-label={props.title}
      onCancel={(e) => {
        e.preventDefault()
        props.close()
      }}
      onClick={(e) => {
        if (e.target === dialog.current) props.close()
      }}
    >
      <header className='modal-head'>
        <h2>{props.title}</h2>
        <button
          type='button'
          className='btn sm icon-only'
          onClick={props.close}
          aria-label={t('Close')}
        >
          <X />
        </button>
      </header>
      {props.children}
    </dialog>
  )
}

export function AcademySearch(props: {
  value: string
  change: (value: string) => void
  admin?: boolean
}) {
  const { t } = useTranslation()
  const input = useRef<HTMLInputElement>(null)
  useEffect(() => {
    function focus(e: KeyboardEvent) {
      const shortcut = (e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k'
      if (
        e.isComposing ||
        document.querySelector('dialog[open],[role=dialog]')
      ) {
        return
      }
      if (e.key === 'Escape' && e.target === input.current) {
        input.current?.blur()
        return
      }
      if (
        !shortcut &&
        (e.key !== '/' ||
          e.metaKey ||
          e.ctrlKey ||
          e.altKey ||
          (e.target instanceof HTMLElement &&
            e.target.closest('input,textarea,select,[contenteditable]')))
      ) {
        return
      }
      e.preventDefault()
      e.stopPropagation()
      if (!input.current) return
      input.current.focus()
      input.current.select()
    }
    window.addEventListener('keydown', focus, true)
    return () => window.removeEventListener('keydown', focus, true)
  }, [])

  return (
    <label className='omnibox'>
      <Search />
      <input
        ref={input}
        type='search'
        value={props.value}
        maxLength={180}
        aria-label={props.admin ? t('Search') : t('Search guides')}
        placeholder={
          props.admin
            ? t('Search titles, tags or platforms…')
            : t('Search guides, tools and topics…')
        }
        onChange={(e) => props.change(e.target.value)}
      />
      <span className='kbd'>/</span>
    </label>
  )
}

export function BookmarkMenu(props: { catalog: Catalog; saved: number[] }) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const items = props.catalog.articles.filter((a) => props.saved.includes(a.id))
  return (
    <>
      <button
        className='btn pill ac-bookmarks'
        type='button'
        aria-label={t('Bookmarks')}
        title={t('Bookmarks')}
        aria-haspopup='dialog'
        onClick={() => setOpen(true)}
      >
        <Bookmark />
        <span className='mono'>{items.length}</span>
      </button>
      {open && (
        <Modal title={t('Bookmarks')} close={() => setOpen(false)}>
          <div className='modal-body ac-bookmark-list'>
            {!items.length && <p>{t('No bookmarked articles yet.')}</p>}
            {items.map((item) => (
              <Link
                className='ac-row'
                key={item.id}
                to='/academy/articles/$id'
                params={{ id: String(item.id) }}
                onClick={() => setOpen(false)}
              >
                <img className='tbl-thumb' src={coverURL(item.cover)} alt='' />
                <strong className='ac-grow'>{item.title}</strong>
              </Link>
            ))}
          </div>
          {items.length > 0 && (
            <footer className='modal-foot'>
              <Link
                to='/academy'
                search={{ tab: 'saved' }}
                onClick={() => setOpen(false)}
                className='btn'
              >
                {t('View all')}
              </Link>
            </footer>
          )}
        </Modal>
      )}
    </>
  )
}

export function ArticleLink(props: {
  item: Article
  className?: string
  children: ReactNode
}) {
  return (
    <Link
      className={props.className}
      to='/academy/articles/$id'
      params={{ id: String(props.item.id) }}
    >
      {props.children}
    </Link>
  )
}

export function ShareButton(props: { collection?: boolean }) {
  const { t } = useTranslation()
  const { copyToClipboard } = useCopyToClipboard()
  return (
    <button
      type='button'
      className={props.collection ? 'btn' : 'btn sm'}
      onClick={() => void copyToClipboard(location.href)}
    >
      <Share2 />
      {props.collection ? t('Copy collection link') : t('Copy link')}
    </button>
  )
}
export function Metadata(props: {
  item: Article
  catalog: Catalog
  featured?: boolean
  done?: boolean
}) {
  const { t } = useTranslation()
  const a = props.item
  return (
    <div className='eyebrow-row'>
      {props.featured && (
        <span className='badge pin'>
          {a.kind === 'guide' ? t('Pinned guide') : t('Pinned')}
        </span>
      )}
      <span className='badge'>
        {props.catalog.categories.find((c) => c.id === a.category)?.name}
      </span>
      {a.platforms && <span className='badge plat'>{a.platforms}</span>}
      {a.verified && (
        <span className='badge fresh'>
          <span className='dot-live' />
          {t('Verified on {{date}}', { date: a.verified })}
        </span>
      )}
      {props.done && <span className='badge fresh'>{t('Read')}</span>}
    </div>
  )
}
export function Duration(props: { item: Article; withFiles?: boolean }) {
  const { t } = useTranslation()
  return (
    <span className='time-label'>
      <Clock />
      {t('{{minutes}} min read', { minutes: props.item.minutes })}
      {props.withFiles && props.item.files.length > 0 && (
        <>
          {' '}
          · {t('Attachments')} {props.item.files.length}
        </>
      )}
    </span>
  )
}

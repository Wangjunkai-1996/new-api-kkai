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
import {
  ArrowLeft,
  ArrowRight,
  ArrowUpRight,
  Bookmark,
  CheckCircle2,
  ChevronRight,
  Download,
  FileText,
  Pen,
} from 'lucide-react'
import { useEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import {
  useAcademy,
  chapters,
  coverURL,
  dateText,
  download,
  type Article,
  type Catalog,
} from './api'
import {
  ArticleLink,
  BookmarkMenu,
  Duration,
  Failure,
  Metadata,
  ShareButton,
} from './common'
import { parseGuide } from './markdown'
import { GuideProse } from './prose'
import { useReading } from './use-reading'

export function ArticlePage(props: { id: number }) {
  const { t } = useTranslation()
  const index = useAcademy<Catalog>(false)
  const query = useAcademy<Article>(false, props.id)
  if (query.isError || index.isError) {
    return (
      <>
        <Link to='/academy'>{t('AI Academy')}</Link>
        <Failure
          error={query.error || index.error}
          retry={() => {
            void query.refetch()
            void index.refetch()
          }}
        />
      </>
    )
  }
  if (!query.data || !index.data) return <p role='status'>{t('Loading...')}</p>
  return <Reader item={query.data} catalog={index.data} />
}

export function Reader(props: {
  item: Article
  catalog: Catalog
  preview?: boolean
}) {
  const { t } = useTranslation()
  const a = props.item
  const c = props.catalog
  const news = a.kind === 'news'
  const topic = !news && c.series.find((s) => s.id === a.series)
  const items = topic ? chapters(c.articles, topic.id) : []
  const index = items.findIndex((item) => item.id === a.id)
  const reading = useReading()
  const done = reading.done.includes(a.id)
  const saved = reading.saved.includes(a.id)
  const user = useAuthStore((s) => s.auth.user)
  const { blocks, headings } = useMemo(() => parseGuide(a.body ?? ''), [a.body])
  const [active, setActive] = useState('')
  const progress = useRef<HTMLDivElement>(null)
  const article = useRef<HTMLElement>(null)
  useEffect(() => {
    const el = article.current
    if (!el) return
    const titles = [
      ...el.querySelectorAll<HTMLElement>('[id^=section-]'),
    ].reverse()
    let frame = 0
    const measure = () => {
      frame = 0
      const atEnd =
        window.scrollY + window.innerHeight >=
        document.documentElement.scrollHeight - 1
      const current = atEnd
        ? titles[0]
        : (titles.find((h) => h.getBoundingClientRect().top <= 110) ??
          titles.at(-1))
      setActive(current?.id ?? '')
      const rect = el.getBoundingClientRect()
      const maxScroll = Math.max(1, rect.height - window.innerHeight + 86)
      if (progress.current) {
        progress.current.style.width = `${100 * Math.min(1, Math.max(0, (86 - rect.top) / maxScroll))}%`
      }
    }
    function schedule() {
      if (!frame) frame = requestAnimationFrame(measure)
    }
    measure()
    const observer = new ResizeObserver(schedule)
    observer.observe(el)
    window.addEventListener('scroll', schedule, { passive: true })
    window.addEventListener('resize', schedule)
    return () => {
      window.removeEventListener('scroll', schedule)
      window.removeEventListener('resize', schedule)
      cancelAnimationFrame(frame)
      observer.disconnect()
    }
  }, [headings])
  const toc = (
    <div className='toc-list'>
      {headings.map((h) => (
        <button
          type='button'
          className={`toc-btn${h.id === active ? ' active' : ''}`}
          aria-current={active === h.id ? 'location' : undefined}
          key={h.id}
          onClick={() =>
            article.current?.querySelector(`#${h.id}`)?.scrollIntoView()
          }
        >
          {h.title}
        </button>
      ))}
    </div>
  )
  const seriesLink = topic && (
    <Link to='/academy/series/$id' params={{ id: topic.id }}>
      {topic.name}
    </Link>
  )
  return (
    <>
      {!props.preview && (
        <>
          <title>{a.title}</title>
          <meta name='description' content={a.summary} />
          <nav className='breadcrumb'>
            <Link to='/academy'>{t('AI Academy')}</Link>
            <ChevronRight />
            {seriesLink || (
              <Link to='/academy' search={{ tab: a.kind }}>
                {a.kind === 'guide' ? t('Guides') : t('Platform news')}
              </Link>
            )}
            <ChevronRight />
            {c.categories.find((x) => x.id === a.category)?.name}
            <BookmarkMenu catalog={c} saved={reading.saved} />
          </nav>
        </>
      )}
      <div ref={progress} className='read-progress' />
      <div className='reader-grid'>
        <article className='reader-main' ref={article}>
          <Metadata item={a} catalog={c} />
          <h1>{a.title}</h1>
          <div className='reader-meta-bar'>
            <div className='author-cluster'>
              <span className='avatar-dot'>K</span>
              <strong>{t('KKAI editorial team')}</strong>
              {a.date > 0 && (
                <span>{new Date(a.date * 1000).toLocaleDateString()}</span>
              )}
              <Duration item={a} />
            </div>
            {!props.preview && (
              <div className='ac-row'>
                <button
                  type='button'
                  className={`btn sm${done ? ' accent' : ''}`}
                  aria-pressed={done}
                  onClick={() => reading.toggle('done', a.id)}
                >
                  <CheckCircle2 />
                  {done ? t('Read') : t('Mark as read')}
                </button>
                <button
                  type='button'
                  className='btn sm'
                  aria-pressed={saved}
                  onClick={() => reading.toggle('saved', a.id)}
                >
                  <Bookmark fill={saved ? 'currentColor' : 'none'} />
                  {saved ? t('Bookmarked') : t('Bookmark')}
                </button>
                <ShareButton />
                {user && user.role >= ROLE.ADMIN && (
                  <Link
                    className='btn sm ghost'
                    to='/academy-admin'
                    search={{ edit: a.id }}
                  >
                    <Pen />
                    {t('Edit')}
                  </Link>
                )}
              </div>
            )}
          </div>
          {news && (
            <div className='guide-prep-box'>
              <div className='prep-row'>
                <span className='prep-key'>{t('Key takeaway')}</span>
                <strong>{a.note || a.summary}</strong>
              </div>
              {a.impact && (
                <div className='prep-row'>
                  <span className='prep-key'>{t('Who is affected')}</span>
                  <span>{a.impact}</span>
                </div>
              )}
              {a.actionAdvice && (
                <div className='prep-row'>
                  <span className='prep-key'>{t('Recommended action')}</span>
                  <span>{a.actionAdvice}</span>
                </div>
              )}
              <div className='prep-row'>
                <span className='prep-key'>{t('Source')}</span>
                {/^https?:\/\//i.test(a.source) ? (
                  <a
                    className='link-more'
                    href={a.source}
                    target='_blank'
                    rel='noopener noreferrer'
                  >
                    {t('Original source')}
                    <ArrowUpRight />
                  </a>
                ) : (
                  <span>{t('KKAI editorial team')}</span>
                )}
              </div>
            </div>
          )}
          {!news && (a.platforms || a.note) && (
            <div className='guide-prep-box'>
              {a.platforms && (
                <div className='prep-row'>
                  <span className='prep-key'>{t('Platform')}</span>
                  <strong>{a.platforms}</strong>
                </div>
              )}
              {a.note && (
                <div className='prep-row'>
                  <span className='prep-key'>{t('Prerequisites')}</span>
                  <span>{a.note}</span>
                </div>
              )}
            </div>
          )}
          {(!news || (a.note && a.note !== a.summary)) && (
            <p className='reader-summary'>{a.summary}</p>
          )}
          {headings.length > 0 && (
            <details className='mobile-toc'>
              <summary>
                {t('Contents')} ({headings.length})
              </summary>
              {toc}
            </details>
          )}
          <GuideProse
            blocks={blocks}
            articleId={props.preview ? undefined : a.id}
          />
          {a.files.length > 0 && (
            <section id='academy-files' className='asset-box'>
              <strong>
                {t('Attachments')} ({a.files.length})
              </strong>
              {a.files.map((file) => (
                <div className='asset-row' key={file.id}>
                  <span className='ac-row'>
                    <FileText />
                    {file.name}
                    <small className='mono'>
                      {Math.ceil(file.size / 1024)} KB
                    </small>
                  </span>
                  {user ? (
                    <button
                      type='button'
                      className='btn sm'
                      onClick={() =>
                        void download(file, props.preview ? undefined : a.id)
                      }
                    >
                      <Download />
                      {t('Download')}
                    </button>
                  ) : (
                    <Link
                      className='btn sm'
                      to='/sign-in'
                      search={{
                        redirect: `${location.pathname}#academy-files`,
                      }}
                    >
                      {t('Sign in to download')}
                    </Link>
                  )}
                </div>
              ))}
            </section>
          )}
          {!props.preview && (
            <nav className='neighbors-bar'>
              {index > 0 ? (
                <ArticleLink item={items[index - 1]} className='btn'>
                  <ArrowLeft />
                  <span>
                    {t('Previous article')} · {items[index - 1].title}
                  </span>
                </ArticleLink>
              ) : (
                <Link className='btn' to='/academy'>
                  <ArrowLeft />
                  {t('Back to Academy')}
                </Link>
              )}
              {index >= 0 && items[index + 1] && (
                <ArticleLink item={items[index + 1]} className='btn primary'>
                  <span>
                    {t('Next article')} · {items[index + 1].title}
                  </span>
                  <ArrowRight />
                </ArticleLink>
              )}
              {topic && !items[index + 1] && (
                <Link
                  className='btn'
                  to='/academy/series/$id'
                  params={{ id: topic.id }}
                >
                  {t('Back to collection')}
                </Link>
              )}
              {!topic && (
                <Link className='btn' to='/academy' search={{ tab: a.kind }}>
                  {news ? t('More news') : t('More guides')}
                  <ArrowRight />
                </Link>
              )}
            </nav>
          )}
        </article>
        <aside className='reader-rail'>
          {headings.length > 0 && (
            <div className='rail-card desktop-toc'>
              <h3>{t('Contents')}</h3>
              {toc}
            </div>
          )}
          <div className='rail-card'>
            <h3>{t('Article details')}</h3>
            <div className='kv-list'>
              {a.platforms && (
                <div className='kv-row'>
                  <span>{t('Platform')}</span>
                  {a.platforms}
                </div>
              )}
              {a.verified && (
                <div className='kv-row'>
                  <span>{t('Last verified')}</span>
                  <span className='mono'>{dateText(a)}</span>
                </div>
              )}
              <div className='kv-row'>
                <span>{t('Reading time')}</span>
                <Duration item={a} />
              </div>
              <div className='ac-row'>
                {[
                  ...new Set(
                    a.tags
                      .split(/[,，]/)
                      .map((tag) => tag.trim())
                      .filter(Boolean)
                  ),
                ].map((tag) => (
                  <Link
                    className='badge'
                    key={tag}
                    to='/academy'
                    search={{ q: tag }}
                  >
                    {tag}
                  </Link>
                ))}
              </div>
              {a.files.length > 0 && (
                <a className='btn primary sm' href='#academy-files'>
                  <Download />
                  {t('Attachments')} · {a.files.length}
                </a>
              )}
            </div>
          </div>
          {!props.preview && topic && (
            <div className='rail-card'>
              <h3>
                {t('Collections')} · {index + 1}/{items.length}
              </h3>
              <Link
                className='ac-row reader-collection'
                to='/academy/series/$id'
                params={{ id: topic.id }}
              >
                <span className='book-cover'>
                  <img alt='' src={coverURL(topic.cover)} />
                </span>
                <span className='ac-grow'>{topic.name}</span>
              </Link>
            </div>
          )}
        </aside>
      </div>
    </>
  )
}

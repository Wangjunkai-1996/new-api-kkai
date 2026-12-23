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
import { Link, getRouteApi } from '@tanstack/react-router'
import { LayoutGrid, List, Pen } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { useAcademy, coverURL, dateText, matches, type Catalog } from './api'
import {
  ArticleLink,
  Duration,
  Metadata,
  Failure,
  BookmarkMenu,
  AcademySearch,
} from './common'
import { Collections, Showcase } from './showcase'
import { useReading } from './use-reading'

const route = getRouteApi('/academy/')

export function Academy() {
  const { t } = useTranslation()
  const query = useAcademy<Catalog>(false)
  const isAdmin = useAuthStore((s) => (s.auth.user?.role ?? 0) >= ROLE.ADMIN)
  const { tab, q = '', category } = route.useSearch()
  const navigate = route.useNavigate()
  const prefs = useReading()
  const filter = JSON.stringify([tab, q, category])
  const [page, setPage] = useState({ filter, limit: 12 })
  const limit = page.filter === filter ? page.limit : 12
  if (query.isPending) return <p role='status'>{t('Loading...')}</p>
  if (query.isError) {
    return <Failure error={query.error} retry={query.refetch} />
  }
  const c = query.data
  const items = [...c.articles].sort((a, b) => b.date - a.date || b.id - a.id)
  const term = q.trim()
  const showHome = !tab && !term && !category
  const showSeries = tab === 'series' && !term
  const list = items.filter((a) => {
    if (tab === 'saved' && !prefs.saved.includes(a.id)) return false
    if ((tab === 'news' || tab === 'guide') && a.kind !== tab) return false
    if (!tab && !term && a.kind === 'news') return false
    return (!category || a.category === category) && matches(a, c, term)
  })
  const channels = [
    [undefined, t('Featured'), undefined],
    ['guide', t('Guides'), items.filter((a) => a.kind === 'guide').length],
    ['news', t('Platform news'), items.filter((a) => a.kind === 'news').length],
    ['series', t('Collections'), c.series.length],
  ] as const
  const tags = [
    ...new Set(
      items.flatMap((a) =>
        a.tags
          .split(/[,，]/)
          .map((x) => x.trim())
          .filter(Boolean)
      )
    ),
  ].slice(0, 7)
  let sectionTitle =
    channels.find(([id]) => id === tab && id)?.[1] || t('Latest guides')
  if (tab === 'saved') sectionTitle = t('Bookmarks')
  if (term) sectionTitle = t('Search results')
  const reset = (
    <Link to='/academy' search={{ tab }} className='btn sm'>
      {t('Reset filters')}
    </Link>
  )
  return (
    <>
      <title>{t('AI Academy')}</title>
      <header className='academy-bar'>
        <div className='academy-title-group'>
          <h1 className='academy-title'>{t('AI Academy')}</h1>
          <nav className='seg-tabs' aria-label={t('AI Academy')}>
            {channels.map(([key, label, count]) => (
              <Link
                key={label}
                to='/academy'
                search={{ tab: key }}
                activeOptions={{ explicitUndefined: true }}
                className={`seg-tab${tab === key ? ' active' : ''}`}
              >
                {label}
                {count !== undefined && (
                  <span className='seg-count'>{count}</span>
                )}
              </Link>
            ))}
          </nav>
        </div>
        <div className='ac-row ac-tools'>
          <BookmarkMenu catalog={c} saved={prefs.saved} />
          {isAdmin && (
            <Link className='btn primary pill' to='/academy-admin'>
              <Pen />
              {t('Publish and manage')}
            </Link>
          )}
          <AcademySearch
            value={q}
            change={(value) =>
              void navigate({
                search: {
                  q: value || undefined,
                  tab: tab === 'series' ? undefined : tab,
                  category,
                },
                replace: true,
                resetScroll: false,
              })
            }
          />
        </div>
      </header>
      {(tags.length > 0 || term) && (
        <div className='topic-strip'>
          <span className='topic-label'>{t('Popular topics')}</span>
          {tags.map((tag) => (
            <Link
              key={tag}
              className='topic-pill'
              to='/academy'
              search={{ q: tag }}
            >
              {tag}
            </Link>
          ))}
          {term && reset}
        </div>
      )}
      {!items.length ? (
        <div className='empty-box'>
          <p>{t('No articles have been published yet.')}</p>
          {isAdmin && (
            <Link to='/academy-admin' className='btn primary'>
              {t('Academy management')}
            </Link>
          )}
        </div>
      ) : (
        <>
          {showHome && <Showcase catalog={c} articles={items} />}
          {(showHome || showSeries) && (
            <Collections catalog={c} all={showSeries} done={prefs.done} />
          )}
          {showSeries && !c.series.length && (
            <div className='empty-box'>{t('No results found')}</div>
          )}
          {!showSeries && (
            <section>
              <header className='sec-head'>
                <h2>
                  {sectionTitle} {term && `“${term}” · ${list.length}`}
                </h2>
                <div className='seg-tabs'>
                  <button
                    type='button'
                    className={`seg-tab${!prefs.list ? ' active' : ''}`}
                    aria-pressed={!prefs.list}
                    onClick={() => prefs.showList(false)}
                  >
                    <LayoutGrid />
                    {t('Cards')}
                  </button>
                  <button
                    type='button'
                    className={`seg-tab${prefs.list ? ' active' : ''}`}
                    aria-pressed={prefs.list}
                    onClick={() => prefs.showList(true)}
                  >
                    <List />
                    {t('Compact list')}
                  </button>
                </div>
              </header>
              <div className='filter-bar'>
                <nav className='chip-row'>
                  <Link
                    className={`chip${!category ? ' active' : ''}`}
                    to='/academy'
                    search={{ q, tab }}
                    resetScroll={false}
                  >
                    {t('All categories')}
                  </Link>
                  {c.categories.map((cat) => (
                    <Link
                      className={`chip${category === cat.id ? ' active' : ''}`}
                      key={cat.id}
                      to='/academy'
                      search={{ q, tab, category: cat.id }}
                      resetScroll={false}
                    >
                      {cat.name}
                    </Link>
                  ))}
                </nav>
              </div>
              {!list.length && (
                <div className='empty-box'>
                  <p>{t('No results found')}</p>
                  {reset}
                </div>
              )}
              <div className={prefs.list ? 'compact-list' : 'cards-grid'}>
                {list.slice(0, limit).map((a) => {
                  const done = prefs.done.includes(a.id)
                  if (prefs.list) {
                    return (
                      <ArticleLink key={a.id} item={a} className='compact-row'>
                        <div>
                          <Metadata catalog={c} item={a} done={done} />
                          <h3>{a.title}</h3>
                          <p>{a.summary}</p>
                        </div>
                        <div>
                          <span className='mono'>{dateText(a)}</span>
                          <Duration item={a} />
                        </div>
                      </ArticleLink>
                    )
                  }
                  return (
                    <ArticleLink key={a.id} item={a} className='article-card'>
                      <div className='card-thumb'>
                        <img loading='lazy' src={coverURL(a.cover)} alt='' />
                        <div className='card-thumb-top'>
                          <span className='thumb-pill'>
                            {a.kind === 'news' ? (
                              t('News brief')
                            ) : (
                              <Duration item={a} />
                            )}
                          </span>
                          {done && (
                            <span className='thumb-pill done'>{t('Read')}</span>
                          )}
                        </div>
                      </div>
                      <div className='card-body'>
                        <div className='card-meta'>
                          <span className='card-cat'>
                            {
                              c.categories.find((x) => x.id === a.category)
                                ?.name
                            }
                          </span>
                          <span className='mono'>{dateText(a)}</span>
                        </div>
                        <h3>{a.title}</h3>
                        <p className='card-summary'>{a.summary}</p>
                        <div className='card-foot'>
                          <span>{a.platforms || a.vendor}</span>
                          {a.files.length === 0 && a.kind === 'guide' && (
                            <span>{t('Step-by-step guide')}</span>
                          )}
                          {a.files.length > 0 && (
                            <span>
                              {t('Attachments')} · {a.files.length}
                            </span>
                          )}
                        </div>
                      </div>
                    </ArticleLink>
                  )
                })}
              </div>
              {limit < list.length && (
                <button
                  type='button'
                  className='btn ac-more'
                  onClick={() => setPage({ filter, limit: limit + 12 })}
                >
                  {t('Load more')}
                </button>
              )}
            </section>
          )}
        </>
      )}
    </>
  )
}

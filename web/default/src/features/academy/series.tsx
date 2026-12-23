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
import { ArrowRight, ChevronRight, CheckCircle2, Clock } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { chapters, coverURL, dateText, useAcademy, type Catalog } from './api'
import { ArticleLink, Failure, BookmarkMenu, ShareButton } from './common'
import { useReading } from './use-reading'

export function SeriesPage(props: { id: string }) {
  const query = useAcademy<Catalog>(false)
  const { t } = useTranslation()
  const { done, saved } = useReading()
  if (query.isPending) return <p role='status'>{t('Loading...')}</p>
  if (query.isError) {
    return <Failure error={query.error} retry={query.refetch} />
  }
  const c = query.data
  const topic = c.series.find((item) => item.id === props.id)
  const items = chapters(c.articles, props.id)
  const remaining = items.filter((a) => !done.includes(a.id))
  const next = remaining[0] ?? items[0]
  if (!topic || !next) {
    return (
      <div className='empty-box'>
        <p>{t('No results found')}</p>
        <Link to='/academy'>{t('AI Academy')}</Link>
      </div>
    )
  }
  const otherTopics = c.series.filter((s) => s.id !== topic.id)
  const completed = items.length - remaining.length
  let action = t('Continue reading')
  if (remaining.length === items.length) action = t('Start with chapter 1')
  if (!remaining.length) action = t('Read again')
  return (
    <>
      <title>{topic.name}</title>
      <nav className='breadcrumb'>
        <Link to='/academy'>{t('AI Academy')}</Link>
        <ChevronRight />
        <Link to='/academy' search={{ tab: 'series' }}>
          {t('Collections')}
        </Link>
        <ChevronRight />
        {topic.name}
        <BookmarkMenu catalog={c} saved={saved} />
      </nav>
      <section className='series-banner'>
        <div className='book-cover'>
          <img src={coverURL(topic.cover)} alt='' />
          {topic.level && <span className='book-spine-tag'>{topic.level}</span>}
        </div>
        <div>
          <div className='eyebrow-row'>
            {topic.level && <span className='badge'>{topic.level}</span>}
            <span className='badge fresh'>
              {t('{{total}} guides', { total: items.length })}
            </span>
            <span className='badge'>
              <Clock />
              {t('{{minutes}} min read', {
                minutes: items.reduce((n, a) => n + a.minutes, 0),
              })}
            </span>
          </div>
          <h1>{topic.name}</h1>
          <p>{topic.intro}</p>
          <div className='ac-row'>
            <ArticleLink className='btn primary' item={next}>
              {action}
              <ArrowRight />
            </ArticleLink>
            <ShareButton collection />
            <span className='time-label'>
              {t('Reading progress')} {completed}/{items.length} (
              {Math.round((100 * completed) / items.length)}%)
            </span>
          </div>
        </div>
      </section>
      <div className='series-layout'>
        <div className='chapter-list'>
          {items.map((a, i) => (
            <ArticleLink key={a.id} item={a} className='chapter-row'>
              <div
                className={`chapter-num${done.includes(a.id) ? ' done' : ''}`}
              >
                {done.includes(a.id) ? (
                  <CheckCircle2 />
                ) : (
                  String(i + 1).padStart(2, '0')
                )}
              </div>
              <img className='chapter-thumb' src={coverURL(a.cover)} alt='' />
              <div>
                <strong>{a.title}</strong>
                <p>{a.summary}</p>
                <div className='eyebrow-row'>
                  {a.platforms && (
                    <span className='badge plat'>{a.platforms}</span>
                  )}
                  <span className='badge'>
                    {t('{{minutes}} min read', { minutes: a.minutes })}
                  </span>
                  <span className='badge mono'>
                    {t('Updated')} {dateText(a)}
                  </span>
                </div>
              </div>
              <ChevronRight className='chapter-arrow' />
            </ArticleLink>
          ))}
        </div>
        <aside className='reader-rail'>
          <div className='rail-card series-prep'>
            <h3>{t('Before you start')}</h3>
            <p>{topic.prep || t('No special tools required.')}</p>
            <h3>{t('Who this is for')}</h3>
            <p>{topic.audience || t('Readers looking for a quick start.')}</p>
          </div>
          {otherTopics.length > 0 && (
            <div className='rail-card'>
              <h3>{t('Other collections')}</h3>
              {otherTopics.map((s) => (
                <Link
                  className='link-more other-series'
                  key={s.id}
                  to='/academy/series/$id'
                  params={{ id: s.id }}
                >
                  <span>{s.name}</span>
                  <ChevronRight />
                </Link>
              ))}
            </div>
          )}
        </aside>
      </div>
    </>
  )
}

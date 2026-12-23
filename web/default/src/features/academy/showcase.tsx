import Anthropic from '@lobehub/icons/es/Anthropic/components/Mono'
import Google from '@lobehub/icons/es/Google/components/Color'
import OpenAI from '@lobehub/icons/es/OpenAI/components/Mono'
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
  ArrowRight,
  ArrowUpRight,
  BookOpen,
  CheckCircle2,
  ChevronLeft,
  ChevronRight,
  Radio,
} from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { chapters, coverURL, dateText, type Article, type Catalog } from './api'
import { ArticleLink, Duration, Metadata } from './common'

function VendorIcon({ name }: { name: string }) {
  switch (name.toLowerCase()) {
    case 'openai':
      return <OpenAI size={16} />
    case 'google':
      return <Google size={16} />
    case 'anthropic':
      return <Anthropic size={16} />
    default:
      return <Radio />
  }
}

export function Showcase(props: { catalog: Catalog; articles: Article[] }) {
  const { t } = useTranslation()
  const [slide, setSlide] = useState(0)
  const picks = props.catalog.picks.flatMap((id) =>
    props.articles.filter((a) => a.id === id)
  )
  const news = props.articles.filter((a) => a.kind === 'news').slice(0, 4)
  const index = slide % Math.max(1, picks.length)
  const a =
    picks[index] ??
    props.articles.find((item) => item.kind === 'guide') ??
    news[0]
  if (!a) return null
  return (
    <section className={`hero-grid${news.length ? '' : ' no-news'}`}>
      <article className='hero-stage'>
        <div className='hero-copy'>
          <div>
            <Metadata
              item={a}
              catalog={props.catalog}
              featured={picks.length > 0}
            />
            <h2>
              <ArticleLink item={a}>{a.title}</ArticleLink>
            </h2>
            <p className='hero-summary'>{a.summary}</p>
            <div className='hero-points'>
              {[...new Set(a.highlights.split('\n').filter(Boolean))]
                .slice(0, 3)
                .map((point) => (
                  <div className='hero-point' key={point}>
                    <CheckCircle2 />
                    <span>{point}</span>
                  </div>
                ))}
            </div>
          </div>
          <footer className='hero-footer'>
            <div className='ac-row'>
              <ArticleLink item={a} className='btn primary'>
                {t('Read full article')}
                <ArrowRight />
              </ArticleLink>
              <Duration item={a} withFiles />
            </div>
            {picks.length > 1 && (
              <div className='slide-controls'>
                <div className='slide-dots'>
                  {picks.map((p, i) => (
                    <button
                      type='button'
                      key={p.id}
                      className={`slide-dot${index === i ? ' active' : ''}`}
                      aria-label={p.title}
                      aria-pressed={index === i}
                      onClick={() => setSlide(i)}
                    />
                  ))}
                </div>
                <button
                  type='button'
                  className='btn sm icon-only'
                  aria-label={t('Previous article')}
                  onClick={() => setSlide(index + picks.length - 1)}
                >
                  <ChevronLeft />
                </button>
                <button
                  type='button'
                  className='btn sm icon-only'
                  aria-label={t('Next article')}
                  onClick={() => setSlide(index + 1)}
                >
                  <ChevronRight />
                </button>
              </div>
            )}
          </footer>
        </div>
        <ArticleLink className='hero-visual' item={a}>
          <div className='hero-visual-media'>
            <img fetchPriority='high' src={coverURL(a.cover)} alt={a.title} />
          </div>
          <div className='hero-visual-scrim'>
            <div>
              <span className='mono'>
                {t('Featured')} · {index + 1} / {Math.max(picks.length, 1)}
              </span>
              <p>
                {a.files.length
                  ? `${t('Attachments')} · ${a.files.length}`
                  : a.platforms || a.vendor}
              </p>
            </div>
            <span className='badge'>
              <ArrowUpRight />
              {t('View')}
            </span>
          </div>
        </ArticleLink>
      </article>
      {news.length > 0 && (
        <aside className='intel-panel'>
          <header className='intel-head'>
            <h2>
              <Radio />
              {t('Platform news')}
            </h2>
            <Link className='link-more' to='/academy' search={{ tab: 'news' }}>
              {t('View all')}
              <ChevronRight />
            </Link>
          </header>
          <div className='intel-list'>
            {news.map((item) => (
              <ArticleLink className='intel-item' key={item.id} item={item}>
                <span className='vendor-chip'>
                  <VendorIcon name={item.vendor} />
                </span>
                <div className='intel-body'>
                  <div className='intel-title'>{item.title}</div>
                  <div className='intel-meta'>
                    <span>{item.vendor}</span>
                    <span className='mono'>{dateText(item)}</span>
                    <span>
                      {
                        props.catalog.categories.find(
                          (c) => c.id === item.category
                        )?.name
                      }
                    </span>
                  </div>
                </div>
              </ArticleLink>
            ))}
          </div>
        </aside>
      )}
    </section>
  )
}

export function Collections(props: {
  catalog: Catalog
  done: number[]
  all: boolean
}) {
  const { t } = useTranslation()
  const topics = props.catalog.series
  if (!topics.length) return null
  return (
    <section>
      <header className='sec-head'>
        <div>
          <h2>
            <BookOpen />
            {t('Guide collections')}
          </h2>
          <p className='sec-sub'>
            {t('Follow the chapters in order and track your progress.')}
          </p>
        </div>
        {!props.all && (
          <Link className='link-more' to='/academy' search={{ tab: 'series' }}>
            {t('View all')} ({topics.length})<ChevronRight />
          </Link>
        )}
      </header>
      <div className='series-grid'>
        {topics.slice(0, props.all ? topics.length : 3).map((topic) => {
          const items = chapters(props.catalog.articles, topic.id)
          const done = items.filter((a) => props.done.includes(a.id)).length
          return (
            <Link
              className='series-card'
              key={topic.id}
              to='/academy/series/$id'
              params={{ id: topic.id }}
            >
              <div className='book-cover'>
                <img loading='lazy' src={coverURL(topic.cover)} alt='' />
                {topic.level && (
                  <span className='book-spine-tag'>{topic.level}</span>
                )}
              </div>
              <div className='series-info'>
                <div>
                  <h3>{topic.name}</h3>
                  <p>{topic.intro}</p>
                </div>
                <div>
                  <div className='series-progress-row'>
                    <span>
                      {t('{{total}} guides', { total: items.length })}
                    </span>
                    <span className={done ? 'mono read-count' : 'mono'}>
                      {done}/{items.length} {t('Read')}
                    </span>
                  </div>
                  <div className='progress-track'>
                    <div
                      className='progress-fill'
                      style={{
                        width: `${(100 * done) / Math.max(1, items.length)}%`,
                      }}
                    />
                  </div>
                </div>
              </div>
            </Link>
          )
        })}
      </div>
    </section>
  )
}

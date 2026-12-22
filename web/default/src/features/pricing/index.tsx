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
import { useCallback, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ErrorState } from '@/components/error-state'
import { PublicLayout } from '@/components/layout'
import { PageTransition } from '@/components/page-transition'
import { isAutoGroupName } from '@/lib/auto-groups'
import { cn } from '@/lib/utils'

import '@/styles/pricing-cosmic.css'

import {
  LoadingSkeleton,
  EmptyState,
  SearchBar,
  PricingTable,
  PricingSidebar,
  PricingToolbar,
  PricingGroupBar,
  PricingHeroAmbient,
  PricingSpotlight,
  ModelCardGrid,
  ModelDetailsDrawer,
} from './components'
import {
  ENDPOINT_TYPES,
  EXCLUDED_GROUPS,
  VIEW_MODES,
  getEndpointOptions,
} from './constants'
import { useFilters } from './hooks/use-filters'
import { usePricingData } from './hooks/use-pricing-data'
import { getGroupRatioLabels } from './lib/model-helpers'

export function Pricing() {
  const { t } = useTranslation()
  const [selectedModelName, setSelectedModelName] = useState<string | null>(
    null
  )

  const {
    models,
    vendors,
    groupRatio,
    groupDisplayNames,
    usableGroup,
    endpointMap,
    autoGroups,
    autoGroupChains,
    modelOrder,
    isLoading,
    error,
    refetch,
    priceRate,
    usdExchangeRate,
  } = usePricingData()

  const {
    searchInput,
    sortBy,
    vendorFilter,
    groupFilter,
    quotaTypeFilter,
    endpointTypeFilter,
    tagFilter,
    tokenUnit,
    viewMode,
    showRechargePrice,
    setSearchInput,
    setSortBy,
    setVendorFilter,
    setGroupFilter,
    setQuotaTypeFilter,
    setEndpointTypeFilter,
    setTagFilter,
    setTokenUnit,
    setViewMode,
    setShowRechargePrice,
    filteredModels,
    hasActiveFilters,
    activeFilterCount,
    availableTags,
    clearFilters,
    clearSearch,
  } = useFilters(models || [], modelOrder)

  const handleModelClick = useCallback((modelName: string) => {
    setSelectedModelName(modelName)
  }, [])

  const selectedModel = useMemo(
    () =>
      selectedModelName
        ? (models || []).find(
            (model) => model.model_name === selectedModelName
          ) || null
        : null,
    [models, selectedModelName]
  )

  const availableGroups = useMemo(
    () =>
      Object.keys(usableGroup || {}).filter(
        (g) =>
          !EXCLUDED_GROUPS.includes(g) && !isAutoGroupName(g, autoGroupChains)
      ),
    [usableGroup, autoGroupChains]
  )

  const groupRatioLabels = useMemo(
    () => getGroupRatioLabels(models, groupRatio),
    [models, groupRatio]
  )
  const endpointOptions = useMemo(
    () => getEndpointOptions(models, t),
    [models, t]
  )
  const endpointQuickOptions = endpointOptions.filter(
    (option) => option.value === ENDPOINT_TYPES.ALL || option.count > 0
  )
  const sidebarProps = {
    quotaTypeFilter,
    endpointTypeFilter,
    vendorFilter,
    groupFilter,
    tagFilter,
    onQuotaTypeChange: setQuotaTypeFilter,
    onEndpointTypeChange: setEndpointTypeFilter,
    onVendorChange: setVendorFilter,
    onGroupChange: setGroupFilter,
    onTagChange: setTagFilter,
    vendors,
    groups: availableGroups,
    groupDisplayNames,
    groupRatioLabels,
    tags: availableTags,
    models,
    endpointOptions,
    hasActiveFilters,
    onClearFilters: clearFilters,
  }

  const showSpotlight = !hasActiveFilters && searchInput.trim() === ''

  const handleClearAll = useCallback(() => {
    clearFilters()
    clearSearch()
  }, [clearFilters, clearSearch])

  const renderPricingContent = () => {
    if (filteredModels.length === 0) {
      return (
        <EmptyState
          searchQuery={searchInput}
          hasActiveFilters={hasActiveFilters}
          onClearFilters={handleClearAll}
        />
      )
    }

    if (viewMode === VIEW_MODES.CARD) {
      return (
        <ModelCardGrid
          models={filteredModels}
          onModelClick={handleModelClick}
          priceRate={priceRate}
          usdExchangeRate={usdExchangeRate}
          tokenUnit={tokenUnit}
          showRechargePrice={showRechargePrice}
          selectedGroup={groupFilter}
          groupDisplayNames={groupDisplayNames}
        />
      )
    }

    return (
      <PricingTable
        models={filteredModels}
        priceRate={priceRate}
        usdExchangeRate={usdExchangeRate}
        tokenUnit={tokenUnit}
        showRechargePrice={showRechargePrice}
        selectedGroup={groupFilter}
        onModelClick={handleModelClick}
        groupDisplayNames={groupDisplayNames}
      />
    )
  }

  if (error) {
    return (
      <PublicLayout showMainContainer={false}>
        <div role='alert' className='kkai-pricing-page px-4 pt-20'>
          <ErrorState
            title={t('Failed to load model pricing')}
            onRetry={() => void refetch()}
          />
        </div>
      </PublicLayout>
    )
  }

  if (isLoading) {
    return (
      <PublicLayout showMainContainer={false}>
        <div className='kkai-pricing-page'>
          <div className='mx-auto w-full max-w-[1800px] px-3 pt-16 pb-8 sm:px-6 sm:pt-20 sm:pb-10 xl:px-8'>
            <LoadingSkeleton viewMode={viewMode} />
          </div>
        </div>
      </PublicLayout>
    )
  }

  return (
    <PublicLayout showMainContainer={false}>
      <div className='kkai-pricing-page'>
        <PricingHeroAmbient />
        <PageTransition className='relative z-10 mx-auto w-full max-w-[1800px] px-3 pt-16 pb-12 sm:px-6 sm:pt-20 sm:pb-16 xl:px-8'>
          <header className='mx-auto mb-6 max-w-4xl pt-4 text-center sm:mb-8 sm:pt-8'>
            <div className='kkai-pricing-eyebrow mb-4 text-xs font-medium'>
              <span aria-hidden className='kkai-pricing-live-dot' />
              <span className='text-muted-foreground'>
                {t('This site currently has {{count}} models enabled', {
                  count: models?.length || 0,
                })}
              </span>
            </div>
            <h1 className='kkai-pricing-title mx-auto w-fit text-[clamp(1.875rem,4.6vw,3.25rem)] leading-[1.12] font-bold tracking-tight text-balance'>
              {t('Model Square and Transparent Pricing')}
            </h1>
            <p className='text-muted-foreground mx-auto mt-3 max-w-2xl text-sm leading-relaxed text-balance sm:text-[15px]'>
              {t(
                'Compare prices across groups, switch between standard and recharge prices, and estimate costs before you call a model.'
              )}
            </p>
            <SearchBar
              value={searchInput}
              onChange={setSearchInput}
              onClear={clearSearch}
              placeholder={t(
                'Search model name, provider, endpoint, or tag...'
              )}
              className='mx-auto mt-5 max-w-[720px] sm:mt-6'
            />
            {endpointQuickOptions.length > 2 && (
              <div
                role='group'
                aria-label={t('Endpoint Type')}
                className='mx-auto mt-3.5 flex max-w-[720px] flex-wrap items-center justify-center gap-2'
              >
                {endpointQuickOptions.map((option) => {
                  const active = endpointTypeFilter === option.value
                  return (
                    <button
                      key={option.value}
                      type='button'
                      aria-pressed={active}
                      onClick={() => setEndpointTypeFilter(option.value)}
                      className={cn(
                        'kkai-pricing-chip inline-flex min-h-[34px] max-w-full cursor-pointer items-center gap-1.5 rounded-full px-3.5 text-xs font-medium',
                        active
                          ? 'font-semibold'
                          : 'text-muted-foreground hover:text-foreground'
                      )}
                    >
                      <span className='[overflow-wrap:anywhere]'>
                        {option.label}
                      </span>
                      <span className='font-mono text-[11px] tabular-nums opacity-70'>
                        {option.count}
                      </span>
                    </button>
                  )
                })}
              </div>
            )}
          </header>

          <PricingGroupBar
            groups={availableGroups}
            groupFilter={groupFilter}
            onGroupChange={setGroupFilter}
            groupDisplayNames={groupDisplayNames}
            groupRatioLabels={groupRatioLabels}
            priceRate={priceRate}
            usdExchangeRate={usdExchangeRate}
            showRechargePrice={showRechargePrice}
          />

          {showSpotlight && (
            <PricingSpotlight
              models={models || []}
              modelOrder={modelOrder}
              onModelClick={handleModelClick}
              priceRate={priceRate}
              usdExchangeRate={usdExchangeRate}
              tokenUnit={tokenUnit}
              showRechargePrice={showRechargePrice}
              selectedGroup={groupFilter}
            />
          )}

          <div className='grid gap-5 xl:grid-cols-[280px_minmax(0,1fr)]'>
            <PricingSidebar
              {...sidebarProps}
              className='hover-scrollbar sticky top-20 hidden max-h-[calc(100dvh-6rem)] self-start overflow-y-auto xl:block'
            />

            <main className='min-w-0 space-y-4'>
              <PricingToolbar
                filteredCount={filteredModels.length}
                totalCount={models?.length}
                sortBy={sortBy}
                onSortChange={setSortBy}
                tokenUnit={tokenUnit}
                onTokenUnitChange={setTokenUnit}
                showRechargePrice={showRechargePrice}
                onRechargePriceChange={setShowRechargePrice}
                viewMode={viewMode}
                onViewModeChange={setViewMode}
                {...sidebarProps}
                activeFilterCount={activeFilterCount}
              />

              {renderPricingContent()}
            </main>
          </div>

          {selectedModel && (
            <ModelDetailsDrawer
              key={JSON.stringify([selectedModel.model_name, groupFilter])}
              open={Boolean(selectedModel)}
              onOpenChange={(open) => {
                if (!open) setSelectedModelName(null)
              }}
              model={selectedModel}
              selectedGroup={groupFilter}
              groupRatio={groupRatio || {}}
              groupDisplayNames={groupDisplayNames}
              usableGroup={usableGroup || {}}
              endpointMap={
                (endpointMap as Record<
                  string,
                  { path?: string; method?: string }
                >) || {}
              }
              autoGroups={autoGroups || []}
              autoGroupChains={autoGroupChains}
              priceRate={priceRate ?? 1}
              usdExchangeRate={usdExchangeRate ?? 1}
              tokenUnit={tokenUnit}
              showRechargePrice={showRechargePrice}
            />
          )}
        </PageTransition>
      </div>
    </PublicLayout>
  )
}

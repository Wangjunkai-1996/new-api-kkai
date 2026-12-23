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
import {
  useIsMutating,
  useMutation,
  useQuery,
  useQueryClient,
} from '@tanstack/react-query'
import type { CellContext } from '@tanstack/react-table'
import { isAxiosError } from 'axios'
import { ArrowRightLeft, Edit3, Loader2, RotateCw } from 'lucide-react'
import {
  createContext,
  useContext,
  useMemo,
  useState,
  type ReactNode,
} from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { GroupBadge } from '@/components/group-badge'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import { useConsoleContract } from '@/hooks/use-console-contract'
import { getUserGroups } from '@/lib/api'

import { updateApiKeyGroup } from '../api'
import { CUSTOM_GROUP } from '../constants'
import { resolveApiKeyGroupFamily } from '../lib/api-key-group-family'
import { groupRoutes } from '../lib/group-routes'
import {
  useCustomGroupCatalog,
  useUserGroupOptions,
} from '../lib/use-custom-group-catalog'
import type { ApiKey } from '../types'
import {
  ApiKeyGroupCombobox,
  type ApiKeyGroupOption,
} from './api-key-group-combobox'
import { ApiKeyGroupSignal } from './api-key-group-signal'
import { ApiKeyGroupBrand, ApiKeyGroupRatio } from './api-key-group-trigger'
import { useApiKeys } from './api-keys-provider'

function useTableGroups(enabled: boolean) {
  const groupsQuery = useQuery({
    queryKey: ['user-groups'],
    queryFn: getUserGroups,
    enabled,
    staleTime: 60_000,
    retry: false,
  })
  const availableGroups = useUserGroupOptions(
    groupsQuery.data?.success ? groupsQuery.data.data : undefined
  )
  return { groupsQuery, availableGroups }
}

const GroupOptionsContext = createContext<ReturnType<
  typeof useTableGroups
> | null>(null)

export function ApiKeyGroupsProvider(props: {
  enabled: boolean
  children: ReactNode
}) {
  const groups = useTableGroups(props.enabled)
  return (
    <GroupOptionsContext value={groups}>{props.children}</GroupOptionsContext>
  )
}

type ApiKeyGroupCellProps = {
  apiKey: ApiKey
  separateActions?: boolean
}

// TanStack mounts the cell function as a component. Its identity must survive
// the column rebuild for the table's relative timestamps.
export function ApiKeyGroupColumn({ row }: CellContext<ApiKey, unknown>) {
  return <ApiKeyGroupCell apiKey={row.original} separateActions />
}

export function ApiKeyGroupCell(props: ApiKeyGroupCellProps) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const { setCurrentRow, setGroupEdit, setOpen, triggerRefresh } = useApiKeys()
  const { contract } = useConsoleContract()
  const supportsInlineGroup =
    contract?.capabilities.includes('token_group_inline') ?? false
  const group = props.apiKey.group ?? ''
  const pending =
    useIsMutating({ mutationKey: ['token-group', props.apiKey.id] }) > 0

  const sharedGroups = useContext(GroupOptionsContext)
  if (!sharedGroups) throw new Error('Missing ApiKeyGroupsProvider')
  const { groupsQuery, availableGroups } = sharedGroups
  const groupsData = groupsQuery.data
  const groupsFailed = groupsQuery.isError || groupsData?.success === false

  const [loadModels, setLoadModels] = useState(false)
  const catalog = useCustomGroupCatalog(
    availableGroups,
    !!contract?.capabilities.includes('token_custom_group'),
    loadModels || group === CUSTOM_GROUP
  )
  const isCustom = catalog.supported && group === CUSTOM_GROUP
  const options = useMemo<ApiKeyGroupOption[]>(() => {
    if (
      !groupsData?.success ||
      !groupsData.data ||
      !group ||
      isCustom ||
      availableGroups.some((option) => option.value === group)
    ) {
      return catalog.options
    }

    return [
      {
        value: group,
        label: group,
        desc: t('Unavailable'),
        disabled: true,
      },
      ...catalog.options,
    ]
  }, [availableGroups, catalog.options, groupsData, group, isCustom, t])

  const selectedOption = options.find((option) => option.value === group)
  const selectedInfo = groupsData?.data?.[group]
  const isAutoGroup = selectedOption?.isAuto || group === 'auto'
  const ratio =
    !isAutoGroup && typeof selectedInfo?.ratio === 'number'
      ? selectedInfo.ratio
      : undefined

  const mutation = useMutation({
    mutationKey: ['token-group', props.apiKey.id],
    mutationFn: async (nextGroup: string) => {
      const result = await updateApiKeyGroup(props.apiKey.id, nextGroup)
      if (!result.success || !result.data) {
        throw new Error(result.message || t('Failed to update token group'))
      }
      return result.data
    },
    onMutate: () => queryClient.cancelQueries({ queryKey: ['keys'] }),
    onSuccess: (updatedToken) => {
      queryClient.setQueriesData<{ items: ApiKey[]; total: number }>(
        { queryKey: ['keys'] },
        (data) =>
          data && {
            ...data,
            items: data.items.map((item) =>
              item.id === updatedToken.id
                ? {
                    ...item,
                    group: updatedToken.group,
                    auto_groups: updatedToken.auto_groups,
                    cross_group_retry: updatedToken.cross_group_retry,
                  }
                : item
            ),
          }
      )
      toast.success(t('Token group updated'))
      triggerRefresh()
    },
    onError: (error) => {
      const serverMessage = isAxiosError<{ message?: string }>(error)
        ? error.response?.data?.message
        : undefined
      toast.error(
        serverMessage || error.message || t('Failed to update token group')
      )
      void groupsQuery.refetch()
    },
  })

  const editGroup = (target: string) => {
    if (pending) return
    setGroupEdit({ id: props.apiKey.id, target })
    setCurrentRow(props.apiKey)
    setOpen('update')
  }
  const handleChange = (nextGroup: string) => {
    if (nextGroup === group || pending) return
    if (isCustom || (catalog.supported && nextGroup === CUSTOM_GROUP)) {
      editGroup(nextGroup)
      return
    }
    mutation.mutate(nextGroup)
  }

  let groupStatusContent: ReactNode
  if (groupsQuery.isPending) {
    groupStatusContent = (
      <span
        role='status'
        className='text-muted-foreground flex items-center justify-center gap-2 px-3 py-6 text-xs'
      >
        <Loader2 className='size-4 animate-spin' />
        {t('Loading...')}
      </span>
    )
  } else if (groupsFailed) {
    groupStatusContent = (
      <div
        role='alert'
        className='flex flex-col items-center gap-3 px-3 py-5 text-center text-xs'
      >
        <span className='text-muted-foreground'>
          {groupsData?.message || t('Request failed')}
        </span>
        <Button
          size='sm'
          variant='outline'
          disabled={groupsQuery.isFetching}
          onClick={() => {
            void groupsQuery.refetch()
          }}
        >
          <RotateCw className='size-3.5' />
          {t('Retry')}
        </Button>
      </div>
    )
  }

  const showChain = props.separateActions && supportsInlineGroup && isCustom
  const { candidates } = catalog
  const modelMatchNames = catalog.query.data?.model_match_names
  const chain = useMemo(() => {
    if (!showChain) return null
    const order = props.apiKey.auto_groups ?? []
    const routes = groupRoutes(
      order,
      candidates,
      props.apiKey.model_limits_enabled
        ? (props.apiKey.model_limits ?? '').split(',').filter(Boolean)
        : [],
      modelMatchNames
    )
    return {
      order,
      byId: new Map(options.map((option) => [option.value, option])),
      total: routes.length,
      backups: routes.filter(([, list]) => list.length > 1).length,
    }
  }, [showChain, props.apiKey, candidates, modelMatchNames, options])

  if (
    group === CUSTOM_GROUP &&
    !catalog.supported &&
    !availableGroups.some((option) => option.value === group)
  ) {
    return (
      <div className='text-muted-foreground text-xs wrap-anywhere'>
        {t('Custom group routing')} · {t('Unavailable')}
        <div>{props.apiKey.auto_groups?.join(' → ')}</div>
      </div>
    )
  }

  if (chain) {
    const { order, byId } = chain
    return (
      <Tooltip>
        <TooltipTrigger
          render={
            <button
              type='button'
              aria-label={`${t('Group')}: ${props.apiKey.name}`}
              disabled={pending}
              className='keys-chain kgrp-trigger'
              onClick={() => editGroup(CUSTOM_GROUP)}
            />
          }
        >
          <span className='keys-chips'>
            {order.slice(0, 2).map((id, i) => {
              const item = byId.get(id)
              return (
                <span key={id} className='keys-step'>
                  <b>#{i + 1}</b>
                  <ApiKeyGroupBrand
                    size={13}
                    family={item && resolveApiKeyGroupFamily(item)}
                  />
                  <strong>{item?.label ?? id}</strong>
                  <ApiKeyGroupRatio ratio={item?.ratio} />
                  <ApiKeyGroupSignal group={id} />
                </span>
              )
            })}
            {order.length > 2 && <span>+{order.length - 2}</span>}
          </span>
          <span className='keys-summary'>
            <span data-retry={props.apiKey.cross_group_retry}>
              {props.apiKey.cross_group_retry
                ? t('Auto failover')
                : t('In order')}
            </span>
            {catalog.query.data &&
              t('{{total}} models · {{backups}} with backups', {
                total: chain.total,
                backups: chain.backups,
              })}
            <span>{t('Edit')}</span>
          </span>
        </TooltipTrigger>
        <TooltipContent className='keys-chain-detail'>
          {order.map((id, i) => (
            <div key={id}>
              #{i + 1} {byId.get(id)?.label ?? id}
              <ApiKeyGroupRatio ratio={byId.get(id)?.ratio} />
              <ApiKeyGroupSignal group={id} />
            </div>
          ))}
        </TooltipContent>
      </Tooltip>
    )
  }

  return (
    <div className='flex max-w-full min-w-0 items-center gap-2'>
      <div className='min-w-0 flex-1'>
        {supportsInlineGroup ? (
          <ApiKeyGroupCombobox
            options={options}
            keyName={props.apiKey.name}
            custom={
              catalog.supported
                ? {
                    groups: isCustom ? (props.apiKey.auto_groups ?? []) : [],
                    onEdit: () => editGroup(CUSTOM_GROUP),
                  }
                : undefined
            }
            value={group}
            onValueChange={handleChange}
            compact
            byModelFamily
            pending={pending}
            disabled={pending}
            onOpen={() => {
              if (catalog.supported) setLoadModels(true)
              if (groupsQuery.isStale && !groupsQuery.isFetching) {
                void groupsQuery.refetch()
              }
            }}
            statusContent={groupStatusContent}
            triggerAriaLabel={`${t('Group')}: ${props.apiKey.name}`}
            placeholder={group || t('User Group')}
            crossGroupRetry={Boolean(
              (isAutoGroup || isCustom) && props.apiKey.cross_group_retry
            )}
          />
        ) : (
          <Button
            type='button'
            variant='outline'
            size='sm'
            className='hover:bg-muted/70 h-auto min-h-8 max-w-full min-w-0 justify-between gap-2 rounded-md border-transparent bg-transparent px-1.5 py-1 text-start shadow-none'
            aria-label={`${t('Group')}: ${props.apiKey.name}`}
            onClick={() => {
              setCurrentRow(props.apiKey)
              setOpen('update')
            }}
          >
            <span className='min-w-0 flex-1 overflow-hidden'>
              <span className='flex min-w-0 items-center gap-1.5 overflow-hidden'>
                <GroupBadge
                  group={group}
                  displayName={
                    isCustom
                      ? t('Custom group ({{count}})', {
                          count: props.apiKey.auto_groups?.length ?? 0,
                        })
                      : selectedOption?.label
                  }
                  isAutoGroup={isAutoGroup}
                  ratio={ratio}
                  className='max-w-[10rem]'
                />
                {(isAutoGroup || isCustom) &&
                  props.apiKey.cross_group_retry && (
                    <StatusBadge
                      label={t('Cross-group')}
                      variant='info'
                      copyable={false}
                      className='hidden shrink-0 text-[10px] xl:inline-flex'
                    />
                  )}
              </span>
            </span>
            <Edit3 className='text-muted-foreground size-3.5 shrink-0' />
          </Button>
        )}
      </div>
      {!props.separateActions && <KeyConnectButton apiKey={props.apiKey} />}
    </div>
  )
}

export function KeyConnectButton(props: ApiKeyGroupCellProps) {
  const { t } = useTranslation()
  const {
    resolveRealKey,
    setResolvedKey,
    setOpen,
    setCurrentRow,
    loadingKeys,
  } = useApiKeys()
  const pending =
    useIsMutating({ mutationKey: ['token-group', props.apiKey.id] }) > 0
  const isCCSwitchLoading = Boolean(loadingKeys[props.apiKey.id])
  const handleOpenCCSwitch = async () => {
    const realKey = await resolveRealKey(props.apiKey.id)
    if (!realKey) return

    setResolvedKey(realKey)
    setCurrentRow(props.apiKey)
    setOpen('cc-switch')
  }

  return (
    <Button
      type='button'
      size='sm'
      disabled={pending || isCCSwitchLoading}
      aria-busy={isCCSwitchLoading}
      aria-label={t('CC Switch')}
      onClick={handleOpenCCSwitch}
      className='keys-connect'
    >
      {isCCSwitchLoading ? (
        <Loader2 aria-hidden='true' className='size-3.5 animate-spin' />
      ) : (
        <ArrowRightLeft aria-hidden='true' className='size-3.5' />
      )}
      {t('CC Switch')}
    </Button>
  )
}

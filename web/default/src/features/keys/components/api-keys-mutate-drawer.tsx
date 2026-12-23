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
import { zodResolver } from '@hookform/resolvers/zod'
import { useQuery } from '@tanstack/react-query'
import { ChevronDown, KeyRound, Settings2 } from 'lucide-react'
import { type ReactNode, useEffect, useMemo, useRef, useState } from 'react'
import { useForm, useWatch, type SubmitErrorHandler } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { DateTimePicker } from '@/components/datetime-picker'
import {
  SideDrawerSection,
  SideDrawerSectionHeader,
  sideDrawerContentClassName,
  sideDrawerFooterClassName,
  sideDrawerFormClassName,
  sideDrawerHeaderClassName,
  sideDrawerSwitchItemClassName,
} from '@/components/drawer-layout'
import { MultiSelect } from '@/components/multi-select'
import { Button } from '@/components/ui/button'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import {
  Form,
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import {
  Sheet,
  SheetClose,
  SheetContent,
  SheetDescription,
  SheetFooter,
  SheetHeader,
  SheetTitle,
} from '@/components/ui/sheet'
import { Switch } from '@/components/ui/switch'
import { Textarea } from '@/components/ui/textarea'
import { RelatedPolicyLink } from '@/features/system-settings/request-policies/related-policy-link'
import { useConsoleContract } from '@/hooks/use-console-contract'
import { useStatus } from '@/hooks/use-status'
import { getUserModels, getUserGroups } from '@/lib/api'
import { isAutoGroupName } from '@/lib/auto-groups'
import { handleServerError } from '@/lib/handle-server-error'
import { requireServerSuccess } from '@/lib/server-error-message'
import { cn } from '@/lib/utils'

import {
  createApiKey,
  updateApiKey,
  patchApiKey,
  getApiKey,
  getTokenAutoGroups,
} from '../api'
import { CUSTOM_GROUP, ERROR_MESSAGES, SUCCESS_MESSAGES } from '../constants'
import {
  getApiKeyFormSchema,
  type ApiKeyFormValues,
  getApiKeyFormDefaultValues,
  transformFormDataToPayload,
  transformApiKeyToFormDefaults,
} from '../lib'
import { getApiKeyChanges, hasSameTokenSettings } from '../lib/api-key-form'
import {
  useCustomGroupCatalog,
  useUserGroupOptions,
} from '../lib/use-custom-group-catalog'
import type { ApiKey, GroupEditIntent } from '../types'
import {
  ApiKeyGroupCombobox,
  ApiKeyGroupMembersPicker,
  type ApiKeyGroupOption,
} from './api-key-group-combobox'
import { ApiKeyQuotaFields } from './api-key-quota-fields'
import { useApiKeys } from './api-keys-provider'
import { AutoGroupOrderEditor } from './auto-group-order-editor'
import { CustomGroupRoutes } from './custom-group-routes'

type ApiKeyMutateDrawerProps = {
  open: boolean
  onOpenChange: (open: boolean) => void
  currentRow?: ApiKey
  initialModel?: string
  initialGroup?: string
  groupEdit?: GroupEditIntent
}

export function ApiKeysMutateDrawer({
  open,
  onOpenChange,
  currentRow,
  groupEdit,
  initialModel,
  initialGroup,
}: ApiKeyMutateDrawerProps) {
  const { t } = useTranslation()
  const isUpdate = !!currentRow
  const currentRowId = currentRow?.id
  const { triggerRefresh, setCreated } = useApiKeys()
  const { status, loading: statusLoading } = useStatus()
  const [membersOpen, setMembersOpen] = useState(false)
  const groupButton = useRef<HTMLButtonElement>(null)
  const [isSubmitting, setIsSubmitting] = useState(false)
  const [selectedCandidateProfile, setSelectedCandidateProfile] =
    useState('auto')
  const [advancedOpen, setAdvancedOpen] = useState(false)
  const [snapshot, setSnapshot] = useState<{
    target: string
    saved?: ApiKey
    partial: boolean
  }>()
  const initializedTarget = snapshot?.target
  const { contract, loading: contractLoading } = useConsoleContract()
  const supportsPatch =
    contract?.capabilities.includes('token_partial_update') ?? false
  const supportsQuotaQuery =
    contract?.capabilities.includes('token_user_quota_query') ?? false
  const defaultUseAutoGroup = status?.default_use_auto_group === true

  // Fetch groups
  const {
    data: groupsData,
    isFetched: groupsFetched,
    isFetching: groupsFetching,
    isError: groupsError,
    refetch: refetchGroups,
  } = useQuery({
    queryKey: ['user-groups'],
    queryFn: async () => requireServerSuccess(await getUserGroups()),
    enabled: open,
    staleTime: 0,
  })

  const {
    data: apiKeyData,
    isFetched: apiKeyFetched,
    isFetching: apiKeyFetching,
  } = useQuery({
    queryKey: ['api-key', currentRowId],
    queryFn: async () =>
      requireServerSuccess(await getApiKey(currentRowId ?? 0)),
    enabled: open && isUpdate && currentRowId !== undefined,
    staleTime: 0,
  })

  const userGroups = useUserGroupOptions(groupsData?.data)
  const catalog = useCustomGroupCatalog(
    userGroups,
    !!contract?.capabilities.includes('token_custom_group'),
    open
  )
  const groups = catalog.options
  const autoGroupNames = useMemo(
    () =>
      new Set(
        groups.filter((group) => group.isAuto).map((group) => group.value)
      ),
    [groups]
  )
  const routingGroupNames = useMemo(() => {
    if (!catalog.supported) return autoGroupNames
    return new Set([...autoGroupNames, CUSTOM_GROUP])
  }, [autoGroupNames, catalog.supported])
  const backendHasAuto = groups.some((group) => group.value === 'auto')
  const formTarget =
    isUpdate && currentRow ? `update:${currentRow.id}` : 'create'
  const candidateGroup =
    initializedTarget === formTarget
      ? selectedCandidateProfile
      : apiKeyData?.data?.group || currentRow?.group || 'auto'
  const customProfile = catalog.supported && candidateGroup === CUSTOM_GROUP
  const autoGroupProfile = isAutoGroupName(candidateGroup, autoGroupNames)
    ? candidateGroup
    : 'auto'
  const {
    data: autoGroupsData,
    isFetched: autoGroupsFetched,
    isFetching: autoGroupsFetching,
    isError: autoGroupsError,
    refetch: refetchAutoGroups,
  } = useQuery({
    queryKey: ['token-auto-groups', autoGroupProfile],
    queryFn: async () =>
      requireServerSuccess(await getTokenAutoGroups(autoGroupProfile)),
    enabled: open && !customProfile,
    staleTime: 0,
  })
  const globalAutoGroups = useMemo(() => {
    if (customProfile) return catalog.candidates.map((group) => group.value)
    const available = new Set(
      groups.filter((group) => !group.isAuto).map((group) => group.value)
    )
    return (autoGroupsData?.data?.groups || []).filter((group) =>
      available.has(group)
    )
  }, [autoGroupsData, groups, customProfile, catalog.candidates])
  const globalAutoGroupOptions = useMemo(() => {
    const groupsByValue = new Map(groups.map((group) => [group.value, group]))
    return globalAutoGroups.flatMap((group) => {
      const option = groupsByValue.get(group)
      return option ? [option] : []
    })
  }, [globalAutoGroups, groups])
  const maxCount = customProfile
    ? catalog.query.data?.max_count
    : autoGroupsData?.data?.max_count
  const maxAutoGroups =
    Number.isInteger(maxCount) && Number(maxCount) > 0 ? Number(maxCount) : 5

  const schema = useMemo(
    () =>
      getApiKeyFormSchema(
        t,
        maxAutoGroups,
        routingGroupNames,
        globalAutoGroups
      ),
    [t, maxAutoGroups, routingGroupNames, globalAutoGroups]
  )
  const form = useForm<ApiKeyFormValues>({
    resolver: zodResolver(schema),
    defaultValues: getApiKeyFormDefaultValues(defaultUseAutoGroup),
  })
  const selectedGroup = useWatch({ control: form.control, name: 'group' })
  const [keyName, order, retry, modelLimits] = useWatch({
    control: form.control,
    name: ['name', 'auto_groups', 'cross_group_retry', 'model_limits'],
  })
  const isCustom = catalog.supported && selectedGroup === CUSTOM_GROUP
  const modelGroup = selectedGroup || undefined
  const { data: modelsData } = useQuery({
    queryKey: ['user-models', modelGroup],
    queryFn: async () => requireServerSuccess(await getUserModels(modelGroup)),
    enabled: open && !isCustom && modelGroup !== CUSTOM_GROUP,
  })
  const models = useMemo(() => {
    if (!isCustom) {
      return [...new Set([...modelLimits, ...(modelsData?.data ?? [])])]
    }
    return [
      ...new Set([
        ...modelLimits,
        ...catalog.candidates.flatMap((option) =>
          order.includes(option.value) ? (option.models ?? []) : []
        ),
      ]),
    ]
  }, [isCustom, modelsData, modelLimits, catalog.candidates, order])
  const savedKey =
    isUpdate && initializedTarget === formTarget ? snapshot?.saved : undefined
  const unavailableGroup =
    savedKey?.group &&
    !(catalog.supported && savedKey.group === CUSTOM_GROUP) &&
    groupsData?.data &&
    !Object.hasOwn(groupsData.data, savedKey.group)
      ? savedKey.group
      : undefined
  const groupOptions = useMemo<ApiKeyGroupOption[]>(() => {
    if (!unavailableGroup || selectedGroup !== unavailableGroup) return groups
    return [
      ...groups,
      {
        value: unavailableGroup,
        label:
          unavailableGroup === CUSTOM_GROUP
            ? t('Custom group routing')
            : unavailableGroup,
        desc: t('Unavailable'),
        disabled: true,
      },
    ]
  }, [groups, selectedGroup, unavailableGroup, t])

  // Load existing data when updating
  useEffect(() => {
    if (!open) {
      form.reset(
        getApiKeyFormDefaultValues(defaultUseAutoGroup && backendHasAuto)
      )
      // oxlint-disable-next-line react/set-state-in-effect -- Reset the draft identity when the controlled drawer closes.
      setSnapshot(undefined)
      setAdvancedOpen(false)
      setMembersOpen(false)
      return
    }
    if (
      contractLoading ||
      (groupEdit && catalog.sitePending) ||
      !groupsFetched ||
      groupsFetching ||
      (!customProfile && (!autoGroupsFetched || autoGroupsFetching))
    ) {
      return
    }
    if (isUpdate && (!apiKeyFetched || apiKeyFetching)) return
    if (!isUpdate && statusLoading) return

    const target = isUpdate && currentRow ? `update:${currentRow.id}` : 'create'
    if (initializedTarget === target) return
    if (isUpdate && currentRow) {
      if (apiKeyData?.success && apiKeyData.data) {
        const defaults = transformApiKeyToFormDefaults(apiKeyData.data)
        if (catalog.supported && groupEdit?.id === currentRow.id) {
          if (groupEdit.target === CUSTOM_GROUP) {
            setMembersOpen(true)
          } else if (
            defaults.group === CUSTOM_GROUP &&
            groups.some((g) => g.value === groupEdit.target)
          ) {
            defaults.group = groupEdit.target
            defaults.auto_groups = []
            defaults.auto_groups_mode = 'inherit'
            defaults.cross_group_retry = isAutoGroupName(
              groupEdit.target,
              autoGroupNames
            )
          }
        }
        form.reset(defaults)
        setAdvancedOpen(
          Boolean(
            defaults.model_limits.length ||
            defaults.allow_ips ||
            defaults.allow_user_quota_query
          )
        )
        setSelectedCandidateProfile(defaults.group || 'auto')
        setSnapshot({ target, saved: apiKeyData.data, partial: supportsPatch })
      }
    } else {
      const defaults = getApiKeyFormDefaultValues(
        defaultUseAutoGroup && backendHasAuto
      )
      if (initialModel) {
        defaults.model_limits = [initialModel]
        setAdvancedOpen(true)
        const selected = groups.find(
          (group) =>
            group.value === initialGroup &&
            !group.disabled &&
            group.value !== CUSTOM_GROUP
        )
        if (selected) {
          defaults.group = selected.value
          defaults.cross_group_retry = !!selected.isAuto
        }
      }
      form.reset(defaults)
      setSelectedCandidateProfile(defaults.group || 'auto')
      setSnapshot({ target, partial: supportsPatch })
    }
  }, [
    open,
    isUpdate,
    currentRow,
    form,
    defaultUseAutoGroup,
    statusLoading,
    backendHasAuto,
    groupsFetched,
    groupsFetching,
    autoGroupsFetched,
    autoGroupsFetching,
    apiKeyData,
    apiKeyFetched,
    apiKeyFetching,
    maxAutoGroups,
    initializedTarget,
    initialModel,
    initialGroup,
    groupEdit,
    catalog.sitePending,
    contractLoading,
    supportsPatch,
    customProfile,
    catalog.supported,
    groups,
    autoGroupNames,
  ])

  const isFormInitialized = initializedTarget === formTarget

  // A saved key can outlive its group. Only replace unsaved choices here.
  useEffect(() => {
    if (
      groups.length === 0 ||
      selectedGroup === savedKey?.group ||
      selectedGroup === CUSTOM_GROUP
    ) {
      return
    }
    const currentGroup = selectedGroup
    if (currentGroup && !groups.some((g) => g.value === currentGroup)) {
      const fallback =
        groups.find((g) => g.value === 'default')?.value ??
        groups[0]?.value ??
        ''
      form.setValue('group', fallback)
      if (isAutoGroupName(currentGroup, autoGroupNames)) {
        form.setValue('auto_groups', [])
        form.setValue('auto_groups_mode', 'inherit')
        form.setValue('cross_group_retry', false)
      }
    }
  }, [groups, form, selectedGroup, savedKey?.group, autoGroupNames])

  const customUnavailable =
    catalog.query.isError ||
    !catalog.query.data ||
    groupsError ||
    groupsFetching ||
    catalog.query.isFetching
  const reservedUnavailable =
    (selectedGroup === CUSTOM_GROUP || savedKey?.group === CUSTOM_GROUP) &&
    !catalog.supported &&
    !userGroups.some((g) => g.value === CUSTOM_GROUP)
  const onSubmit = async (data: ApiKeyFormValues) => {
    if (membersOpen || reservedUnavailable || (isCustom && customUnavailable)) {
      return
    }
    if (
      isAutoGroupName(data.group, autoGroupNames) &&
      (!autoGroupsData?.success || autoGroupsFetching || autoGroupsError)
    ) {
      return
    }
    setIsSubmitting(true)
    try {
      const basePayload = transformFormDataToPayload(data, routingGroupNames)
      if (!supportsQuotaQuery) delete basePayload.allow_user_quota_query

      if (isUpdate && currentRow) {
        if (
          savedKey &&
          unavailableGroup &&
          data.group === unavailableGroup &&
          !isAutoGroupName(data.group, autoGroupNames)
        ) {
          // The catalog can no longer identify a retired named Auto profile.
          // Omitting its order lets the server preserve the stored override.
          delete basePayload.auto_groups
          basePayload.cross_group_retry = savedKey.cross_group_retry
        }
        if (!savedKey) return
        const changes = getApiKeyChanges(savedKey, data, basePayload)
        const confirmation =
          catalog.supported &&
          savedKey.group === CUSTOM_GROUP &&
          data.group !== CUSTOM_GROUP
            ? { confirm_custom_group_exit: true as const }
            : {}
        let result
        if (snapshot?.partial || supportsPatch) {
          // Never retry an unsuccessful PATCH as a full replacement.
          result = await patchApiKey(savedKey.id, {
            ...changes,
            ...confirmation,
          })
        } else {
          // Older servers require the full form. Refuse to replace a stale snapshot.
          const latest = requireServerSuccess(await getApiKey(savedKey.id)).data
          if (!latest || !hasSameTokenSettings(savedKey, latest)) {
            toast.error(
              t('Token settings changed. Reopen the editor and try again.')
            )
            return
          }
          result = await updateApiKey({
            ...basePayload,
            id: savedKey.id,
            ...confirmation,
            remain_quota: changes.remain_quota ?? latest.remain_quota,
            model_limits_enabled:
              changes.model_limits_enabled ?? latest.model_limits_enabled,
          })
        }
        if (result.success) {
          toast.success(t(SUCCESS_MESSAGES.API_KEY_UPDATED))
          onOpenChange(false)
          triggerRefresh()
        } else {
          handleServerError(result, t(ERROR_MESSAGES.UPDATE_FAILED))
        }
      } else {
        // Create mode - handle batch creation
        const count = data.tokenCount || 1
        let successCount = 0
        const made: { id: number; name: string }[] = []

        for (let i = 0; i < count; i++) {
          const name =
            i === 0 && data.name
              ? data.name
              : `${data.name || 'default'}-${crypto.randomUUID().slice(0, 6)}`
          try {
            const result = await createApiKey({ ...basePayload, name })
            if (!result.success) {
              handleServerError(result, t(ERROR_MESSAGES.CREATE_FAILED))
              break
            }
            successCount++
            if (result.data?.id) made.push({ id: result.data.id, name })
          } catch (error) {
            handleServerError(error, t(ERROR_MESSAGES.CREATE_FAILED))
            break
          }
        }

        if (successCount > 0) {
          setCreated(made)
          toast.success(
            t('Successfully created {{count}} API Key(s)', {
              count: successCount,
            })
          )
          onOpenChange(false)
          triggerRefresh()
        }
      }
    } catch (error) {
      handleServerError(error, t(ERROR_MESSAGES.UNEXPECTED))
    } finally {
      setIsSubmitting(false)
    }
  }

  const onInvalid: SubmitErrorHandler<ApiKeyFormValues> = () => {
    toast.error(t('Please fix the highlighted fields before saving'))
  }

  const handleSetExpiry = (months: number, days: number, hours: number) => {
    if (months === 0 && days === 0 && hours === 0) {
      form.setValue('expired_time', null)
      return
    }

    const now = new Date()
    now.setMonth(now.getMonth() + months)
    now.setDate(now.getDate() + days)
    now.setHours(now.getHours() + hours)

    form.setValue('expired_time', now)
  }

  const memberSelection = useMemo(() => {
    if (isCustom) return order
    if (
      selectedGroup &&
      (catalog.candidates.some((g) => g.value === selectedGroup) ||
        (!catalog.query.data &&
          groups.some(
            (g) => g.value === selectedGroup && !g.isAuto && g.value !== 'auto'
          )))
    ) {
      return [selectedGroup]
    }
    return []
  }, [
    isCustom,
    order,
    selectedGroup,
    catalog.candidates,
    catalog.query.data,
    groups,
  ])
  const [autoGroupsMode, ips, quotaQuery] = useWatch({
    control: form.control,
    name: ['auto_groups_mode', 'allow_ips', 'allow_user_quota_query'],
  })

  const restrictionCount =
    Number(modelLimits.length > 0) +
    Number(Boolean(ips?.trim())) +
    Number(supportsQuotaQuery && quotaQuery)
  const fallbackHint = retry
    ? t(
        'If the preferred group is unavailable, the next matching group may cost more.'
      )
    : t(
        'Only the first matching group is used. Requests fail if it is unavailable.'
      )
  let catalogStatus: ReactNode
  if (catalog.query.isError || groupsError) {
    catalogStatus = (
      <div
        className='text-destructive flex items-center justify-center gap-3 text-sm'
        role='alert'
      >
        {t('Failed to load groups')}
        <Button
          type='button'
          variant='outline'
          size='sm'
          onClick={() => {
            if (groupsError) void refetchGroups()
            if (catalog.query.isError) void catalog.query.refetch()
          }}
        >
          {t('Retry')}
        </Button>
      </div>
    )
  } else if (!catalog.query.data || !groupsData) {
    catalogStatus = <span role='status'>{t('Loading...')}</span>
  } else if (!catalog.candidates.length) {
    catalogStatus = (
      <span role='status'>
        {t('No groups are available for this account.')}
      </span>
    )
  }

  function chooseSingle(group: string) {
    setMembersOpen(false)
    if (group === selectedGroup) return
    form.setValue('group', group, { shouldDirty: true })
    setSelectedCandidateProfile(group)
    const hadCustomOrder = form.getValues('auto_groups_mode') === 'custom'
    form.setValue('auto_groups', [], {
      shouldDirty: true,
    })
    form.setValue('auto_groups_mode', 'inherit', {
      shouldDirty: true,
    })
    form.clearErrors('auto_groups')
    if (hadCustomOrder && !isCustom) {
      toast.info(t('Changing the group restored its default order.'))
    }
    if (isAutoGroupName(group, autoGroupNames)) {
      form.setValue('cross_group_retry', true, {
        shouldDirty: true,
      })
      return
    }
    form.setValue('cross_group_retry', false, {
      shouldDirty: true,
    })
  }
  const submitLabel = isUpdate ? t('Save changes') : t('Create token')
  const immediate =
    groupEdit?.target === CUSTOM_GROUP &&
    groupEdit.id === currentRowId &&
    (snapshot?.partial ?? supportsPatch) &&
    catalog.supported
  const saveOrder = async (ids: string[], nextRetry = true) => {
    if (!immediate) {
      form.setValue('group', CUSTOM_GROUP, { shouldDirty: true })
      setSelectedCandidateProfile(CUSTOM_GROUP)
      form.setValue('auto_groups_mode', 'custom', { shouldDirty: true })
      form.setValue('auto_groups', ids, { shouldDirty: true })
      form.setValue('cross_group_retry', nextRetry, { shouldDirty: true })
      form.clearErrors('auto_groups')
      return
    }
    if (!savedKey || customUnavailable || isSubmitting) return
    setIsSubmitting(true)
    try {
      const result = await patchApiKey(savedKey.id, {
        group: CUSTOM_GROUP,
        auto_groups: ids,
        cross_group_retry: nextRetry,
      })
      if (!result.success) {
        handleServerError(result, t(ERROR_MESSAGES.UPDATE_FAILED))
        return
      }
      toast.success(t('Token group updated'))
      onOpenChange(false)
      triggerRefresh()
    } catch (error) {
      handleServerError(error, t(ERROR_MESSAGES.UNEXPECTED))
    } finally {
      setIsSubmitting(false)
    }
  }
  const picker = (
    <ApiKeyGroupMembersPicker
      open={membersOpen}
      onOpenChange={immediate ? onOpenChange : setMembersOpen}
      returnFocus={immediate ? undefined : groupButton}
      keyName={keyName}
      options={catalog.candidates}
      singleOptions={groupOptions}
      onSingle={chooseSingle}
      selected={memberSelection}
      draft={{
        retry: !isCustom || !!retry,
        modelLimits,
        modelMatchNames: catalog.query.data?.model_match_names,
        immediate,
        saving: isSubmitting,
        refreshing: customUnavailable,
      }}
      maxCount={catalog.query.data?.max_count ?? 5}
      statusContent={catalogStatus}
      onConfirm={saveOrder}
    />
  )
  if (open && immediate && isFormInitialized && membersOpen) return picker

  return (
    <Sheet open={open} onOpenChange={onOpenChange}>
      <SheetContent
        className={sideDrawerContentClassName(
          'keys-drawer max-w-none sm:!max-w-[560px]'
        )}
      >
        <SheetHeader className={sideDrawerHeaderClassName()}>
          <SheetDescription>{t('API token management')}</SheetDescription>
          <SheetTitle>
            {isUpdate ? t('Edit API token') : t('Create API token')}
          </SheetTitle>
        </SheetHeader>
        <Form {...form}>
          <form
            id='api-key-form'
            noValidate
            onSubmit={form.handleSubmit(onSubmit, onInvalid)}
            aria-busy={!isFormInitialized}
            inert={!isFormInitialized || isSubmitting ? true : undefined}
            className={sideDrawerFormClassName('gap-5')}
          >
            <SideDrawerSection>
              <SideDrawerSectionHeader
                title={t('Basic Information')}
                className='keys-section-header'
                icon={<KeyRound className='size-4' />}
                iconTone='info'
              />
              <FormField
                control={form.control}
                name='name'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel className='keys-required'>{t('Name')}</FormLabel>
                    <FormControl>
                      <Input
                        {...field}
                        required
                        placeholder='claude-code-prod, cursor-personal'
                      />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />

              <FormField
                control={form.control}
                name='group'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Group')}</FormLabel>
                    <FormControl>
                      <ApiKeyGroupCombobox
                        byModelFamily
                        compact
                        ref={groupButton}
                        keyName={keyName}
                        crossGroupRetry={isCustom && !!retry}
                        custom={
                          catalog.supported
                            ? {
                                groups: isCustom ? order : [],
                                onEdit: () => setMembersOpen(true),
                              }
                            : undefined
                        }
                        options={groupOptions}
                        value={field.value}
                        onValueChange={chooseSingle}
                        placeholder={t('Select a group')}
                      />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />

              {catalog.supported &&
                savedKey?.group === CUSTOM_GROUP &&
                !isCustom &&
                isFormInitialized && (
                  <p className='text-destructive text-sm' role='status'>
                    {t(
                      'Saving will clear the custom group order for this API key.'
                    )}
                  </p>
                )}
              {isAutoGroupName(selectedGroup, routingGroupNames) && (
                <details
                  key={selectedGroup}
                  className='keys-order'
                  open={
                    isCustom ||
                    autoGroupsMode === 'custom' ||
                    autoGroupsError ||
                    !!form.formState.errors.auto_groups
                  }
                >
                  <summary>
                    <span>
                      {isCustom ? t('Multiple groups') : t('Auto group order')}
                    </span>
                    <span>
                      {t('{{groups}} groups', {
                        groups:
                          autoGroupsMode === 'custom'
                            ? order.length
                            : globalAutoGroupOptions.length,
                      })}
                    </span>
                    <ChevronDown size={14} />
                  </summary>
                  <FormField
                    control={form.control}
                    name='auto_groups'
                    render={({ field }) => (
                      <FormItem>
                        {!isCustom && (
                          <>
                            <FormLabel className='sr-only'>
                              {t('Auto group order')}
                            </FormLabel>
                            <FormDescription>
                              {t(
                                'Choose and order the groups this API key will try.'
                              )}
                            </FormDescription>
                            {autoGroupsError && (
                              <div
                                role='alert'
                                className='text-destructive text-sm'
                              >
                                {t('Failed to load groups')}
                                <Button
                                  type='button'
                                  variant='outline'
                                  size='sm'
                                  onClick={() => void refetchAutoGroups()}
                                >
                                  {t('Retry')}
                                </Button>
                              </div>
                            )}
                          </>
                        )}
                        {isCustom && catalogStatus}
                        <FormControl>
                          <AutoGroupOrderEditor
                            onEditMembers={
                              isCustom ? () => setMembersOpen(true) : undefined
                            }
                            value={field.value}
                            mode={autoGroupsMode}
                            options={globalAutoGroupOptions}
                            globalOptions={globalAutoGroupOptions}
                            maxCount={maxAutoGroups}
                            onChange={(value) => {
                              form.setValue('auto_groups_mode', value.mode, {
                                shouldDirty: true,
                                shouldValidate: false,
                              })
                              form.setValue('auto_groups', value.groups, {
                                shouldDirty: true,
                                shouldValidate: true,
                              })
                            }}
                          />
                        </FormControl>
                        <FormMessage />
                      </FormItem>
                    )}
                  />
                  <FormField
                    control={form.control}
                    name='cross_group_retry'
                    render={({ field }) => (
                      <FormItem className={sideDrawerSwitchItemClassName()}>
                        <div className='flex flex-col gap-0.5'>
                          <FormLabel className='text-sm'>
                            {isCustom
                              ? t('Automatic group fallback')
                              : t('Cross-group retry')}
                          </FormLabel>
                          <FormDescription className='line-clamp-2 text-xs sm:line-clamp-none'>
                            {isCustom
                              ? fallbackHint
                              : t(
                                  'When enabled, if channels in the current group fail, it will try channels in the next group in order.'
                                )}
                            <RelatedPolicyLink section='routing' />
                          </FormDescription>
                        </div>
                        <FormControl>
                          <Switch
                            checked={!!field.value}
                            onCheckedChange={field.onChange}
                          />
                        </FormControl>
                      </FormItem>
                    )}
                  />
                </details>
              )}

              {isCustom && !catalogStatus && (
                <CustomGroupRoutes
                  groups={order}
                  options={catalog.candidates}
                  modelLimits={modelLimits}
                  modelMatchNames={catalog.query.data?.model_match_names}
                  retry={!!retry}
                />
              )}
              <FormField
                control={form.control}
                name='expired_time'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Expiration Time')}</FormLabel>
                    <div className='grid gap-2'>
                      <FormControl>
                        <DateTimePicker
                          value={field.value ?? undefined}
                          onChange={(date) => field.onChange(date ?? null)}
                          placeholder={t('Never expires')}
                          className='min-w-0 [&_input[type=time]]:w-24 sm:[&_input[type=time]]:w-32'
                        />
                      </FormControl>
                      <div className='keys-expiry grid grid-cols-4 gap-2 sm:flex'>
                        <Button
                          type='button'
                          variant='outline'
                          size='sm'
                          className='px-2 text-xs sm:px-3 sm:text-sm'
                          aria-pressed={!field.value}
                          onClick={() => handleSetExpiry(0, 0, 0)}
                        >
                          {t('Never')}
                        </Button>
                        <Button
                          type='button'
                          variant='outline'
                          size='sm'
                          className='px-2 text-xs sm:px-3 sm:text-sm'
                          onClick={() => handleSetExpiry(1, 0, 0)}
                        >
                          {t('1 Month')}
                        </Button>
                        <Button
                          type='button'
                          variant='outline'
                          size='sm'
                          className='px-2 text-xs sm:px-3 sm:text-sm'
                          onClick={() => handleSetExpiry(0, 1, 0)}
                        >
                          {t('1 Day')}
                        </Button>
                        <Button
                          type='button'
                          variant='outline'
                          size='sm'
                          className='px-2 text-xs sm:px-3 sm:text-sm'
                          onClick={() => handleSetExpiry(0, 0, 1)}
                        >
                          {t('1 Hour')}
                        </Button>
                      </div>
                    </div>
                    <FormMessage />
                  </FormItem>
                )}
              />

              {!isUpdate && (
                <FormField
                  control={form.control}
                  name='tokenCount'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{t('Quantity')}</FormLabel>
                      <FormControl>
                        <Input
                          {...field}
                          type='number'
                          min='1'
                          placeholder={t('Number of keys to create')}
                          onChange={(e) =>
                            field.onChange(
                              Number.parseInt(e.target.value, 10) || 1
                            )
                          }
                        />
                      </FormControl>
                      <FormDescription>
                        {t(
                          'Create multiple API keys at once (random suffix will be added to names)'
                        )}
                      </FormDescription>
                      <FormMessage />
                    </FormItem>
                  )}
                />
              )}
            </SideDrawerSection>

            <ApiKeyQuotaFields />
            <Collapsible open={advancedOpen} onOpenChange={setAdvancedOpen}>
              <SideDrawerSection>
                <CollapsibleTrigger
                  render={
                    <button
                      type='button'
                      className='hover:bg-muted/40 flex w-full items-center gap-3 rounded-md py-1.5 text-left transition-colors'
                    />
                  }
                >
                  <SideDrawerSectionHeader
                    className='keys-section-header flex-1'
                    title={t('Advanced Settings')}
                    icon={<Settings2 className='size-4' />}
                  />
                  <span className='text-muted-foreground hidden text-xs sm:inline'>
                    {t('Model Limits')} · IP
                    {supportsQuotaQuery && ` · ${t('Quota query')}`}
                  </span>
                  {restrictionCount > 0 && (
                    <span className='keys-badge'>{restrictionCount}</span>
                  )}
                  <ChevronDown
                    className={cn(
                      'text-muted-foreground size-4 shrink-0 transition-transform',
                      advancedOpen && 'rotate-180'
                    )}
                  />
                </CollapsibleTrigger>
                <CollapsibleContent>
                  <div className='flex flex-col gap-4 pt-2'>
                    <FormField
                      control={form.control}
                      name='model_limits'
                      render={({ field }) => (
                        <FormItem>
                          <FormLabel>{t('Model Limits')}</FormLabel>
                          <FormControl>
                            <MultiSelect
                              options={models.map((m) => ({
                                label: m,
                                value: m,
                              }))}
                              selected={field.value}
                              onChange={field.onChange}
                              placeholder={t(
                                'Select models (empty for allow all)'
                              )}
                            />
                          </FormControl>
                          <FormDescription>
                            {t('Limit which models can be used with this key')}
                          </FormDescription>
                          <FormMessage />
                        </FormItem>
                      )}
                    />

                    <FormField
                      control={form.control}
                      name='allow_ips'
                      render={({ field }) => (
                        <FormItem>
                          <FormLabel>
                            {t('IP Whitelist (supports CIDR)')}
                          </FormLabel>
                          <FormControl>
                            <Textarea
                              {...field}
                              className='min-h-20 resize-none'
                              placeholder={t(
                                'One IP per line (empty for no restriction)'
                              )}
                              rows={3}
                            />
                          </FormControl>
                          <FormDescription>
                            {t(
                              'Do not over-trust this feature. IP may be spoofed. Please use with nginx, CDN and other gateways.'
                            )}
                          </FormDescription>
                          <FormMessage />
                        </FormItem>
                      )}
                    />

                    {supportsQuotaQuery && (
                      <FormField
                        control={form.control}
                        name='allow_user_quota_query'
                        render={({ field }) => (
                          <FormItem className={sideDrawerSwitchItemClassName()}>
                            <div className='flex flex-col gap-0.5'>
                              <FormLabel className='text-sm'>
                                {t('Allow querying user quota')}
                              </FormLabel>
                              <FormDescription className='text-xs'>
                                {t(
                                  "When enabled, this API key can be used to check your account's remaining and used quota."
                                )}
                              </FormDescription>
                            </div>
                            <FormControl>
                              <Switch
                                checked={field.value}
                                onCheckedChange={field.onChange}
                              />
                            </FormControl>
                          </FormItem>
                        )}
                      />
                    )}
                  </div>
                </CollapsibleContent>
              </SideDrawerSection>
            </Collapsible>
          </form>
        </Form>
        <SheetFooter className={sideDrawerFooterClassName()}>
          <SheetClose
            render={<Button variant='outline' className='w-full sm:w-auto' />}
          >
            {t('Close')}
          </SheetClose>
          <Button
            type='button'
            onClick={form.handleSubmit(onSubmit, onInvalid)}
            disabled={
              !isFormInitialized ||
              membersOpen ||
              reservedUnavailable ||
              (isCustom && (customUnavailable || !order.length)) ||
              isSubmitting ||
              (isAutoGroupName(selectedGroup, autoGroupNames) &&
                (autoGroupsFetching || autoGroupsError))
            }
            className='w-full sm:w-auto'
          >
            {isSubmitting ? t('Saving...') : submitLabel}
          </Button>
        </SheetFooter>
        {catalog.supported && isFormInitialized && membersOpen && picker}
      </SheetContent>
    </Sheet>
  )
}

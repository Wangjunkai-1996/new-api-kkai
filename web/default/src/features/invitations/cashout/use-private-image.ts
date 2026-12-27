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
import { useEffect, useState } from 'react'

import { cashoutErrorStatus, readCashoutImage } from './api'

export function usePrivateImage(
  path?: string,
  onForbidden?: () => void,
  auditToken?: string
) {
  const [image, setImage] = useState<{
    path: string
    url?: string
    previewToken?: string
    auditToken?: string
  }>()
  useEffect(() => {
    if (!path) {
      return
    }
    const controller = new AbortController()
    let url = ''
    readCashoutImage(path, controller.signal, auditToken)
      .then(({ blob, previewToken }) => {
        if (controller.signal.aborted) return
        url = URL.createObjectURL(blob)
        setImage({ path, url, previewToken, auditToken })
      })
      .catch((error: unknown) => {
        if (controller.signal.aborted) return
        setImage({ path, auditToken })
        if ([401, 403].includes(cashoutErrorStatus(error) ?? 0)) onForbidden?.()
      })
    return () => {
      controller.abort()
      if (url) URL.revokeObjectURL(url)
    }
  }, [path, onForbidden, auditToken])
  if (!path || image?.path !== path || image.auditToken !== auditToken) {
    return { url: undefined, failed: false }
  }
  return {
    url: image.url,
    failed: !image.url,
    previewToken: image.previewToken,
  }
}

import { useEffect, useState } from 'react'

import verifySignature from 'utils/workers/scriptVerification'

const HUB_BUTTON_URL = 'https://traefik.github.io/traefiklabs-hub-button-app/main-v1.js'
const HUB_BUTTON_DEFINITION_TIMEOUT_MS = 10_000
const PUBLIC_KEY = 'MCowBQYDK2VwAyEAY0OZFFE5kSuqYK6/UprTL5RmvQ+8dpPTGMCw1MiO/Gs='

const useHubUpgradeButton = (showHubButton: boolean) => {
  const [status, setStatus] = useState<'idle' | 'loading' | 'ready' | 'error'>(() =>
    customElements.get('hub-button-app') ? 'ready' : 'idle',
  )
  const [scriptBlobUrl, setScriptBlobUrl] = useState<string | null>(null)

  useEffect(() => {
    if (showHubButton && status === 'loading') {
      let cancelled = false
      let definitionTimeout: number | undefined

      const verifyAndLoadScript = async () => {
        try {
          const { verified, scriptContent: content } = await verifySignature(
            HUB_BUTTON_URL,
            `${HUB_BUTTON_URL}.sig`,
            PUBLIC_KEY,
          )
          if (cancelled) return
          if (!verified || !content) {
            setStatus('error')
          } else {
            const blob = new Blob([content], { type: 'application/javascript' })
            const blobUrl = URL.createObjectURL(blob)

            setScriptBlobUrl(blobUrl)
            await Promise.race([
              customElements.whenDefined('hub-button-app'),
              new Promise<never>((_, reject) => {
                definitionTimeout = window.setTimeout(
                  () => reject(new Error('Hub button registration timed out')),
                  HUB_BUTTON_DEFINITION_TIMEOUT_MS,
                )
              }),
            ])
            if (!cancelled) setStatus('ready')
          }
        } catch {
          if (cancelled) return
          setScriptBlobUrl(null)
          setStatus('error')
        }
      }

      verifyAndLoadScript()

      return () => {
        cancelled = true
        window.clearTimeout(definitionTimeout)
      }
    }
  }, [showHubButton, status])

  useEffect(() => {
    if (scriptBlobUrl) return () => URL.revokeObjectURL(scriptBlobUrl)
  }, [scriptBlobUrl])

  const load = () => {
    if (showHubButton && (status === 'idle' || status === 'error')) {
      setStatus(customElements.get('hub-button-app') ? 'ready' : 'loading')
    }
  }

  return { status, scriptBlobUrl, load }
}

export default useHubUpgradeButton

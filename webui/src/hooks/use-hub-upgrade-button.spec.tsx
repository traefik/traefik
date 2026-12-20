import { act, renderHook, waitFor } from '@testing-library/react'

import useHubUpgradeButton from './use-hub-upgrade-button'

import verifySignature from 'utils/workers/scriptVerification'

vi.mock('utils/workers/scriptVerification')

const mockVerifySignature = vi.mocked(verifySignature)

describe('useHubUpgradeButton Hook', () => {
  let originalCreateObjectURL: typeof URL.createObjectURL
  let originalRevokeObjectURL: typeof URL.revokeObjectURL
  const mockBlobUrl = 'blob:http://localhost:3000/mock-blob-url'

  beforeEach(() => {
    originalCreateObjectURL = URL.createObjectURL
    originalRevokeObjectURL = URL.revokeObjectURL
    URL.createObjectURL = vi.fn(() => mockBlobUrl)
    URL.revokeObjectURL = vi.fn()
  })

  afterEach(() => {
    vi.useRealTimers()
    URL.createObjectURL = originalCreateObjectURL
    URL.revokeObjectURL = originalRevokeObjectURL
    vi.clearAllMocks()
    vi.restoreAllMocks()
  })

  it('should stay idle when showHubButton is false', () => {
    const { result, rerender } = renderHook(useHubUpgradeButton, { initialProps: false })
    act(() => result.current.load())
    expect(result.current.status).toBe('idle')

    rerender(true)

    expect(result.current.status).toBe('idle')
    expect(mockVerifySignature).not.toHaveBeenCalled()
  })

  it('should wait for the verified script to define the custom element', async () => {
    let defineButton: (element: CustomElementConstructor) => void
    const definition = new Promise<CustomElementConstructor>((resolve) => {
      defineButton = resolve
    })
    vi.spyOn(customElements, 'whenDefined').mockReturnValue(definition)
    const mockScriptContent = new ArrayBuffer(8)
    mockVerifySignature.mockResolvedValue({
      verified: true,
      scriptContent: mockScriptContent,
    })

    const { result } = renderHook(() => useHubUpgradeButton(true))
    act(() => result.current.load())

    await waitFor(() => {
      expect(mockVerifySignature).toHaveBeenCalledWith(
        'https://traefik.github.io/traefiklabs-hub-button-app/main-v1.js',
        'https://traefik.github.io/traefiklabs-hub-button-app/main-v1.js.sig',
        'MCowBQYDK2VwAyEAY0OZFFE5kSuqYK6/UprTL5RmvQ+8dpPTGMCw1MiO/Gs=',
      )
    })

    await waitFor(() => expect(result.current.scriptBlobUrl).toBe(mockBlobUrl))
    expect(URL.createObjectURL).toHaveBeenCalledWith(expect.any(Blob))
    expect(result.current.status).toBe('loading')
    expect(customElements.whenDefined).toHaveBeenCalledWith('hub-button-app')

    await act(async () => defineButton(class extends HTMLElement {}))
    expect(result.current.status).toBe('ready')
  })

  it('should allow a retry if the verified script never defines the custom element', async () => {
    vi.useFakeTimers()
    mockVerifySignature.mockResolvedValue({ verified: true, scriptContent: new ArrayBuffer(8) })
    vi.spyOn(customElements, 'whenDefined')
      .mockReturnValueOnce(new Promise(() => {}))
      .mockResolvedValueOnce(class extends HTMLElement {})

    const { result } = renderHook(() => useHubUpgradeButton(true))
    await act(async () => result.current.load())

    await act(async () => {
      await vi.advanceTimersByTimeAsync(9_999)
    })
    expect(result.current.status).toBe('loading')

    await act(async () => {
      await vi.advanceTimersByTimeAsync(1)
    })
    expect(result.current.status).toBe('error')
    expect(result.current.scriptBlobUrl).toBeNull()
    expect(URL.revokeObjectURL).toHaveBeenCalledWith(mockBlobUrl)

    await act(async () => result.current.load())
    expect(result.current.status).toBe('ready')
    expect(mockVerifySignature).toHaveBeenCalledTimes(2)
    expect(vi.getTimerCount()).toBe(0)
  })

  it('should reuse the custom element if it registers between timeout and retry', async () => {
    vi.useFakeTimers()
    mockVerifySignature.mockResolvedValue({ verified: true, scriptContent: new ArrayBuffer(8) })
    vi.spyOn(customElements, 'whenDefined').mockReturnValue(new Promise(() => {}))
    const { result } = renderHook(() => useHubUpgradeButton(true))
    await act(async () => result.current.load())
    await act(async () => {
      await vi.advanceTimersByTimeAsync(10_000)
    })
    expect(result.current.status).toBe('error')

    vi.spyOn(customElements, 'get').mockReturnValue(class extends HTMLElement {})
    act(() => result.current.load())

    expect(result.current.status).toBe('ready')
    expect(result.current.scriptBlobUrl).toBeNull()
    expect(mockVerifySignature).toHaveBeenCalledTimes(1)
  })

  it('should reuse the custom element on remount without verifying the script again', () => {
    const { unmount } = renderHook(() => useHubUpgradeButton(true))
    unmount()

    vi.spyOn(customElements, 'get').mockReturnValue(class extends HTMLElement {})
    const { result } = renderHook(() => useHubUpgradeButton(true))

    expect(customElements.get).toHaveBeenCalledWith('hub-button-app')
    expect(result.current.status).toBe('ready')
    expect(result.current.scriptBlobUrl).toBeNull()
    expect(mockVerifySignature).not.toHaveBeenCalled()
  })

  it('should allow another attempt when verification fails', async () => {
    mockVerifySignature.mockResolvedValue({
      verified: false,
    })

    const { result } = renderHook(() => useHubUpgradeButton(true))
    act(() => result.current.load())

    await waitFor(() => {
      expect(mockVerifySignature).toHaveBeenCalled()
    })

    await waitFor(() => {
      expect(result.current.status).toBe('error')
    })

    expect(result.current.scriptBlobUrl).toBeNull()
    expect(URL.createObjectURL).not.toHaveBeenCalled()
    act(() => result.current.load())
    expect(mockVerifySignature).toHaveBeenCalledTimes(2)
  })

  it('should handle verification errors gracefully', async () => {
    mockVerifySignature.mockRejectedValue(new Error('Verification failed'))

    const { result } = renderHook(() => useHubUpgradeButton(true))
    act(() => result.current.load())

    await waitFor(() => {
      expect(mockVerifySignature).toHaveBeenCalled()
    })

    await waitFor(() => {
      expect(result.current.status).toBe('error')
    })

    expect(result.current.scriptBlobUrl).toBeNull()
  })

  it('should create blob with correct MIME type', async () => {
    const mockScriptContent = new ArrayBuffer(8)
    mockVerifySignature.mockResolvedValue({
      verified: true,
      scriptContent: mockScriptContent,
    })

    const { result } = renderHook(() => useHubUpgradeButton(true))
    act(() => result.current.load())

    await waitFor(() => {
      expect(URL.createObjectURL).toHaveBeenCalled()
    })
    const blobCall = vi.mocked(URL.createObjectURL).mock.calls[0][0] as Blob
    expect(blobCall).toBeInstanceOf(Blob)
    expect(blobCall.type).toBe('application/javascript')
  })
})

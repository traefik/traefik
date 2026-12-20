import { http, HttpResponse } from 'msw'

import App, { Routes } from './App'

import { VersionProvider } from 'contexts/version'
import { server } from 'mocks/server'
import { HubDemoProvider } from 'pages/hub-demo/demoNavContext'
import { resetCache } from 'pages/hub-demo/HubDashboard'
import { act, fireEvent, render, renderWithProviders, screen, waitFor } from 'utils/test'
import verifySignature from 'utils/workers/scriptVerification'

vi.mock('utils/workers/scriptVerification')

describe('<App />', () => {
  test('renders without crashing the initial page (dashboard)', () => {
    const { getByTestId } = render(<App />)
    expect(getByTestId('proxy-main-nav')).toBeInTheDocument()
  })
})

describe('Hub resources', () => {
  const manifest = {
    routes: [{ path: '/gateway', label: 'Gateway', icon: 'gateway', contentPath: 'gateway' }],
  }
  const upgradeButton = { name: 'Upgrade to Traefik Hub' }
  const renderDashboard = (route = '/') =>
    renderWithProviders(
      <VersionProvider>
        <HubDemoProvider basePath="/hub-dashboard">
          <Routes />
        </HubDemoProvider>
      </VersionProvider>,
      { route },
    )

  beforeEach(() => {
    resetCache()
    vi.stubGlobal('innerWidth', 1440)
    vi.mocked(verifySignature)
      .mockReset()
      .mockResolvedValue({
        verified: true,
        scriptContent: new TextEncoder().encode(JSON.stringify(manifest)).buffer,
      })
    vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:mock-url')
    vi.spyOn(customElements, 'whenDefined').mockResolvedValue(class extends HTMLElement {})
  })

  afterEach(() => {
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
  })

  it('only loads the manifest when the demo menu is first opened', async () => {
    const { container } = renderDashboard()
    expect(verifySignature).not.toHaveBeenCalled()

    const menu = screen.getByRole('button', { name: /API management demo/i })
    fireEvent.click(menu)
    await waitFor(() => expect(container.querySelector('a[href="/hub-dashboard/gateway"]')).toBeInTheDocument())
    fireEvent.click(menu)
    fireEvent.click(menu)
    expect(verifySignature).toHaveBeenCalledTimes(1)
    expect(verifySignature).toHaveBeenCalledWith(
      expect.stringMatching(/\/routes\.json$/),
      expect.stringMatching(/\/routes\.json\.sig$/),
      expect.any(String),
    )
  })

  it('retries an unavailable demo when the menu is closed and reopened', async () => {
    vi.mocked(verifySignature).mockResolvedValueOnce({ verified: false })
    renderDashboard()

    const menu = screen.getByRole('button', { name: /API management demo/i })
    fireEvent.click(menu)
    expect(await screen.findByText('Demo unavailable')).toBeInTheDocument()
    expect(verifySignature).toHaveBeenCalledTimes(1)
    fireEvent.click(menu)
    expect(screen.queryByText('Demo unavailable')).not.toBeInTheDocument()
    fireEvent.click(menu)
    expect(await screen.findByRole('link', { name: /Gateway$/ })).toBeInTheDocument()
    expect(verifySignature).toHaveBeenCalledTimes(2)
  })

  it('offers a compact retry button when the demo is unavailable in the navigation rail', async () => {
    vi.stubGlobal('innerWidth', 390)
    vi.mocked(verifySignature).mockResolvedValueOnce({ verified: false })
    const { container } = renderDashboard()

    fireEvent.click(screen.getByRole('button', { name: /API management demo/i }))
    const retry = await screen.findByRole('button', { name: 'Demo unavailable. Retry' })
    expect(screen.queryByText('Demo unavailable')).not.toBeInTheDocument()
    fireEvent.click(retry)
    await waitFor(() => expect(container.querySelector('a[href="/hub-dashboard/gateway"]')).toBeInTheDocument())
    expect(verifySignature).toHaveBeenCalledTimes(2)
  })

  it('shows the local upgrade button after /api/version and loads the widget only on click', async () => {
    const { container } = renderDashboard()
    expect(screen.queryByRole('button', upgradeButton)).not.toBeInTheDocument()

    const button = await screen.findByRole('button', upgradeButton)
    expect(button).toHaveAttribute('title', 'Loads the button from traefik.github.io')
    expect(verifySignature).not.toHaveBeenCalled()

    button.focus()
    fireEvent.click(button)
    await waitFor(() => expect(container.querySelector('hub-button-app')).toBeInTheDocument())
    expect(container.querySelector('hub-button-app')?.parentElement).toHaveFocus()
    expect(button).not.toBeInTheDocument()
    await waitFor(() => expect(document.head.querySelector('script[src="blob:mock-url"]')).toBeInTheDocument())
    expect(verifySignature).toHaveBeenCalledTimes(1)
    expect(verifySignature).toHaveBeenCalledWith(
      expect.stringMatching(/\/main-v1\.js$/),
      expect.stringMatching(/\/main-v1\.js\.sig$/),
      expect.any(String),
    )
  })

  it('leaves focus on the body when the upgrade button is clicked without focus', async () => {
    const { container } = renderDashboard()
    const button = await screen.findByRole('button', upgradeButton)
    expect(document.body).toHaveFocus()

    fireEvent.click(button)

    await waitFor(() => expect(container.querySelector('hub-button-app')).toBeInTheDocument())
    expect(document.body).toHaveFocus()
  })

  it('keeps focus on the help menu when focus moves there while the widget loads', async () => {
    let finishVerification: () => void
    vi.mocked(verifySignature).mockReturnValueOnce(
      new Promise((resolve) => {
        finishVerification = () => resolve({ verified: true, scriptContent: new ArrayBuffer(8) })
      }),
    )
    const { container } = renderDashboard()
    const button = await screen.findByRole('button', upgradeButton)
    button.focus()
    fireEvent.click(button)
    expect(button).toBeDisabled()

    const help = screen.getByTestId('help-menu')
    help.focus()
    await act(async () => finishVerification())

    expect(container.querySelector('hub-button-app')).toBeInTheDocument()
    expect(help).toHaveFocus()
  })

  it('allows retrying the upgrade button after verification fails', async () => {
    vi.mocked(verifySignature).mockResolvedValueOnce({ verified: false })
    const { container } = renderDashboard()

    fireEvent.click(await screen.findByRole('button', upgradeButton))
    const retry = await screen.findByRole('button', { name: 'Retry loading button' })
    expect(URL.createObjectURL).not.toHaveBeenCalled()
    fireEvent.click(retry)
    await waitFor(() => expect(container.querySelector('hub-button-app')).toBeInTheDocument())
    expect(verifySignature).toHaveBeenCalledTimes(2)
  })

  it('keeps the upgrade button hidden when dashboard ads are disabled', async () => {
    server.use(http.get('/api/version', () => HttpResponse.json({ Version: '3.6.0', disableDashboardAd: true })))
    renderDashboard()
    expect(await screen.findByText('3.6.0')).toBeInTheDocument()
    expect(screen.queryByRole('button', upgradeButton)).not.toBeInTheDocument()
    expect(verifySignature).not.toHaveBeenCalled()
  })

  it('loads direct demo links without requesting the upgrade button', async () => {
    const { container } = renderDashboard('/hub-dashboard/gateway')
    expect(screen.queryByText('404')).not.toBeInTheDocument()
    await waitFor(() => expect(container.querySelector('hub-ui-demo-app')).toHaveAttribute('path', 'gateway'))
    expect(vi.mocked(verifySignature).mock.calls.map(([url]) => url)).toEqual([
      expect.stringMatching(/\/routes\.json$/),
      expect.stringMatching(/\/hub-ui-demo\.js$/),
    ])
  })
})

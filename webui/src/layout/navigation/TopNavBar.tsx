import {
  Box,
  Button,
  CSS,
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuPortal,
  DropdownMenuTrigger,
  Flex,
  Link,
  Text,
  Tooltip,
} from '@traefik-labs/faency'
import { useContext, useMemo, useRef } from 'react'
import { Helmet } from 'react-helmet-async'
import { FiBookOpen, FiChevronLeft, FiGithub, FiHeart, FiHelpCircle } from 'react-icons/fi'
import { useLocation } from 'react-router'

import { DARK_PRIMARY_COLOR, LIGHT_PRIMARY_COLOR } from '../Page'

import ThemeSwitcher from 'components/ThemeSwitcher'
import { VersionContext } from 'contexts/version'
import { useRouterReturnTo } from 'hooks/use-href-with-return-to'
import useHubUpgradeButton from 'hooks/use-hub-upgrade-button'
import { useIsDarkMode } from 'hooks/use-theme'
import breakpoints from 'utils/breakpoints'

const hubButtonLabels = { idle: 'Upgrade to Traefik Hub', loading: 'Loading…', error: 'Retry loading button' }

const TopNavBarBackLink = () => {
  const { returnTo, returnToLabel } = useRouterReturnTo()
  const { pathname } = useLocation()

  if (!returnTo || pathname.includes('hub-dashboard')) return <Box />

  return (
    <Flex css={{ alignItems: 'center', gap: '$2' }}>
      <Link href={returnTo}>
        <Button as="div" ghost variant="secondary" css={{ boxShadow: 'none', p: 0, pr: '$2' }}>
          <FiChevronLeft style={{ paddingRight: '4px' }} />
          {returnToLabel || 'Back'}
        </Button>
      </Link>
    </Flex>
  )
}

export const TopNav = ({ css, noHubButton = false }: { css?: CSS; noHubButton?: boolean }) => {
  const { version, showHubButton } = useContext(VersionContext)
  const isDarkMode = useIsDarkMode()

  const parsedVersion = useMemo(() => {
    if (!version) {
      return 'master'
    }
    if (version === 'dev') {
      return 'master'
    }
    const matches = version.match(/^(v?\d+\.\d+)/)
    return matches ? 'v' + matches[1] : 'master'
  }, [version])

  const displayUpgradeToHubButton = showHubButton && !noHubButton
  const { status, scriptBlobUrl, load } = useHubUpgradeButton(displayUpgradeToHubButton)
  const focusWidget = useRef(false)

  return (
    <>
      {displayUpgradeToHubButton && scriptBlobUrl && (
        <Helmet>
          <meta
            httpEquiv="Content-Security-Policy"
            content="script-src 'self' blob: 'unsafe-inline'; object-src 'none'; base-uri 'self';"
          />
          <script src={scriptBlobUrl} type="module"></script>
        </Helmet>
      )}
      <Flex as="nav" role="navigation" justify="space-between" align="center" css={{ mb: '$6', ...css }}>
        <TopNavBarBackLink />
        <Flex
          gap={2}
          align="center"
          wrap="wrap"
          justify="end"
          css={{ [`@media (max-width: ${breakpoints.mobileL})`]: { gap: '$1' } }}
        >
          {displayUpgradeToHubButton && status !== 'ready' && (
            <Button
              variant="primary"
              css={{ [`@media (max-width: ${breakpoints.mobileL})`]: { px: '$2', fontSize: '$1' } }}
              title="Loads the button from traefik.github.io"
              onClick={(event) => {
                focusWidget.current = event.currentTarget === document.activeElement
                load()
              }}
              disabled={status === 'loading'}
            >
              {hubButtonLabels[status]}
            </Button>
          )}
          {displayUpgradeToHubButton && status === 'ready' && (
            <Box
              tabIndex={-1}
              ref={(wrapper) => {
                if (!wrapper || !focusWidget.current) return
                focusWidget.current = false
                if (document.activeElement === document.body) wrapper.focus()
              }}
              css={{ fontFamily: '$rubik', fontWeight: '500 !important' }}
            >
              <hub-button-app
                key={`dark-mode-${isDarkMode}`}
                style={{
                  backgroundColor: isDarkMode ? DARK_PRIMARY_COLOR : LIGHT_PRIMARY_COLOR,
                  fontWeight: 'inherit',
                }}
              />
            </Box>
          )}
          <Tooltip content="Sponsor" side="bottom">
            <Link href="https://github.com/sponsors/traefik" target="_blank">
              <Button as="div" ghost css={{ px: '$2', boxShadow: 'none' }}>
                <FiHeart size={20} color="#db61a2" />
              </Button>
            </Link>
          </Tooltip>
          <ThemeSwitcher />

          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button ghost variant="secondary" css={{ px: '$2', boxShadow: 'none' }} data-testid="help-menu">
                <FiHelpCircle size={20} />
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuPortal>
              <DropdownMenuContent align="end" css={{ zIndex: 9999 }}>
                <DropdownMenuGroup>
                  <DropdownMenuItem css={{ height: '$6', cursor: 'pointer' }}>
                    <Link
                      href={`https://doc.traefik.io/traefik/${parsedVersion}`}
                      target="_blank"
                      css={{ textDecoration: 'none', '&:hover': { textDecoration: 'none' } }}
                    >
                      <Flex align="center" gap={2}>
                        <FiBookOpen size={20} />
                        <Text>Documentation</Text>
                      </Flex>
                    </Link>
                  </DropdownMenuItem>
                  <DropdownMenuItem css={{ height: '$6', cursor: 'pointer' }}>
                    <Link
                      href="https://github.com/traefik/traefik/"
                      target="_blank"
                      css={{ textDecoration: 'none', '&:hover': { textDecoration: 'none' } }}
                    >
                      <Flex align="center" gap={2}>
                        <FiGithub size={20} />
                        <Text>Github Repository</Text>
                      </Flex>
                    </Link>
                  </DropdownMenuItem>
                </DropdownMenuGroup>
              </DropdownMenuContent>
            </DropdownMenuPortal>
          </DropdownMenu>
        </Flex>
      </Flex>
    </>
  )
}

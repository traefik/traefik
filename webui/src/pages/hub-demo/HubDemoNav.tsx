import { Badge, Box, Button, Flex, Text } from '@traefik-labs/faency'
import { useContext } from 'react'
import { BsChevronRight } from 'react-icons/bs'
import { FiRefreshCw } from 'react-icons/fi'

import { HubDemoContext } from './demoNavContext'
import { HubIcon } from './icons'

import { SpinnerLoader } from 'components/SpinnerLoader'
import Tooltip from 'components/Tooltip'
import { BasicNavigationItem, LAPTOP_BP } from 'layout/navigation'

const ApimDemoNavMenu = ({
  isResponsive,
  isSmallScreen,
  isExpanded,
  onSidePanelToggle,
}: {
  isResponsive: boolean
  isSmallScreen: boolean
  isExpanded: boolean
  onSidePanelToggle: (isOpen: boolean) => void
}) => {
  const { navigationItems, isOpen, toggleMenu, isLoading, retry } = useContext(HubDemoContext)
  const isRail = isSmallScreen && isResponsive

  return (
    <Flex direction="column" css={{ borderTop: '1px solid $colors$tableRowBorder', borderRadius: 0, pt: '$3' }}>
      <Flex
        as="button"
        type="button"
        aria-label="API management demo"
        aria-expanded={isOpen}
        align="center"
        css={{
          color: '$grayBlue9',
          my: '$2',
          cursor: 'pointer',
          background: 'none',
          border: 0,
          p: 0,
          font: 'inherit',
          textAlign: 'inherit',
        }}
        onClick={toggleMenu}
      >
        <BsChevronRight
          size={12}
          style={{
            transform: isOpen ? 'rotate(90deg)' : 'unset',
            transition: 'transform 0.3s ease-in-out',
          }}
        />
        {isRail ? (
          <Tooltip label="Hub demo">
            <Box css={{ ml: 4, color: '$navButtonText' }}>
              <HubIcon width={20} />
            </Box>
          </Tooltip>
        ) : (
          <>
            <Text
              css={{
                fontWeight: 600,
                textTransform: 'uppercase',
                letterSpacing: 0.2,
                color: '$grayBlue9',
                ml: 8,
                [`@media (max-width:${LAPTOP_BP}px)`]: isResponsive ? { display: 'none' } : undefined,
              }}
            >
              API management
            </Text>
            <Badge variant="green" css={{ ml: '$2' }}>
              Demo
            </Badge>
          </>
        )}
      </Flex>

      <Box css={{ mt: '$1', transition: 'max-height 0.3s ease-out', maxHeight: isOpen ? 500 : 0, overflow: 'hidden' }}>
        {isOpen && isLoading && <SpinnerLoader />}
        {isOpen && !isLoading && !navigationItems && (
          <Flex align="center" justify={isRail ? 'center' : 'space-between'}>
            {!isRail && <Text>Demo unavailable</Text>}
            <Button ghost onClick={retry} aria-label="Demo unavailable. Retry" title="Demo unavailable. Retry">
              {isRail ? <FiRefreshCw size={16} /> : 'Retry'}
            </Button>
          </Flex>
        )}
        {navigationItems?.map((route, idx) => (
          <BasicNavigationItem
            key={`apim-${idx}`}
            route={route}
            isSmallScreen={isSmallScreen}
            isExpanded={isExpanded}
            onSidePanelToggle={onSidePanelToggle}
          />
        ))}
      </Box>
    </Flex>
  )
}

export default ApimDemoNavMenu

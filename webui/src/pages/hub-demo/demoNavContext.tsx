import { createContext, useState } from 'react'
import { RouteObject, useMatch } from 'react-router'

import { useHubDemo } from './use-hub-demo'

export const HubDemoContext = createContext<{
  routes: RouteObject[] | null
  navigationItems: HubDemo.NavItem[] | null
  isOpen: boolean
  toggleMenu: () => void
  retry: () => void
  isLoading: boolean
  isLoadingDemoPage: boolean
}>({
  routes: null,
  navigationItems: null,
  isOpen: false,
  toggleMenu: () => {},
  retry: () => {},
  isLoading: false,
  isLoadingDemoPage: false,
})

export const HubDemoProvider = ({ basePath, children }) => {
  const isDemoPage = !!useMatch(`${basePath}/*`)
  const [isOpen, setIsOpen] = useState(isDemoPage)
  const toggleMenu = () => setIsOpen((open) => !open)
  const demo = useHubDemo(basePath, isOpen || isDemoPage)
  const isLoadingDemoPage = isDemoPage && demo.isLoading

  return (
    <HubDemoContext.Provider value={{ ...demo, isOpen, toggleMenu, isLoadingDemoPage }}>
      {children}
    </HubDemoContext.Provider>
  )
}

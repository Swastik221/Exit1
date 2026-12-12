import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { AppIdentity } from '@wallet-ui/react-native-kit'
import { MobileWalletProvider } from '@wallet-ui/react-native-kit'
import { HeroUINativeProvider } from 'heroui-native/provider'
import { View } from 'react-native'
import { GestureHandlerRootView } from 'react-native-gesture-handler'
import type { PropsWithChildren, ReactNode } from 'react'

import { ClusterProvider, useAppCluster } from '@/features/cluster/data-access/cluster-provider'
import { createClusterProps } from '@/features/cluster/data-access/create-cluster-props'
import { ExitAuthProvider } from '@/features/auth/data-access/auth-provider'
import { ExitWalletProvider } from '@/features/exit-wallet/data-access/exit-wallet-provider'
import { ice } from '@/features/ice'
import { configureNotificationHandling } from '@/features/notifications/data-access/push-notifications'
import { NotificationsController } from '@/features/notifications/notifications-controller'
import { ShellUiThemeStatusBar } from '@/features/shell/ui/shell-ui-theme-status-bar'
import { env } from '@/lib/config/env'

// Wallets show this identity in their consent UI. MWA/Seeker Connect require an absolute https URI.
const identity: AppIdentity = { name: env.appName, uri: env.appIdentityUri }
const queryClient = new QueryClient()
const clusterConfig = createClusterProps()

configureNotificationHandling()

export function AppProviders({ children }: { children: ReactNode }) {
  return (
    <GestureHandlerRootView style={{ flex: 1 }}>
      <HeroUINativeProvider config={{ devInfo: { stylingPrinciples: false } }}>
        <QueryClientProvider client={queryClient}>
          <ClusterProvider store={clusterConfig.store}>
            <AppWalletProviders>{children}</AppWalletProviders>
          </ClusterProvider>
        </QueryClientProvider>
      </HeroUINativeProvider>
    </GestureHandlerRootView>
  )
}

function AppWalletProviders({ children }: PropsWithChildren) {
  const { cluster } = useAppCluster()

  return (
    <MobileWalletProvider cluster={cluster} identity={identity}>
      <ExitWalletProvider>
        <ExitAuthProvider>
          <NotificationsController />
          <View style={{ backgroundColor: ice.background, flex: 1 }}>
            {children}
            <ShellUiThemeStatusBar />
          </View>
        </ExitAuthProvider>
      </ExitWalletProvider>
    </MobileWalletProvider>
  )
}

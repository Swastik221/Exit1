import { useExitWallet } from '@/features/exit-wallet/data-access/exit-wallet-provider'
import { MonitorUiAlerts } from '@/features/monitor/ui/monitor-ui-alerts'
import { MonitorUiBackendStatus } from '@/features/monitor/ui/monitor-ui-backend-status'
import { MonitorUiDemo } from '@/features/monitor/ui/monitor-ui-demo'
import { MonitorUiHoldings } from '@/features/monitor/ui/monitor-ui-holdings'
import { MonitorUiWalletCard } from '@/features/monitor/ui/monitor-ui-wallet-card'
import { MonitorUiWatchlist } from '@/features/monitor/ui/monitor-ui-watchlist'
import { ShellUiPage } from '@/features/shell/ui/shell-ui-page'

export function MonitorFeatureEntry() {
  const { address } = useExitWallet()

  return (
    <ShellUiPage>
      <MonitorUiBackendStatus />
      <MonitorUiWalletCard />
      {address ? (
        <>
          <MonitorUiAlerts wallet={address} />
          <MonitorUiHoldings wallet={address} />
          <MonitorUiWatchlist wallet={address} />
          <MonitorUiDemo wallet={address} />
        </>
      ) : null}
    </ShellUiPage>
  )
}

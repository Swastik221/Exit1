import { isAddress } from '@solana/kit'
import { useRouter } from 'expo-router'
import { useState } from 'react'
import { Text } from 'react-native'

import { Button, Field, Panel, type } from '@/features/exit-ui/brutal'

/** Paste a mint to read its verdict before buying, or for a token this wallet does not hold. */
export function MonitorUiCheckToken() {
  const router = useRouter()
  const [value, setValue] = useState('')
  const mint = value.trim()
  const valid = isAddress(mint)

  const open = () => {
    if (!valid) return
    setValue('')
    router.push({ pathname: '/token/[mint]', params: { mint } })
  }

  return (
    <Panel title="Check a token">
      <Field
        accessibilityLabel="Token mint address"
        autoCapitalize="none"
        autoCorrect={false}
        invalid={!!mint && !valid}
        onChangeText={setValue}
        onSubmitEditing={open}
        placeholder="Paste a mint address"
        returnKeyType="go"
        value={value}
      />
      {mint && !valid ? <Text style={type.muted}>That is not a Solana address.</Text> : null}
      <Button isDisabled={!valid} onPress={open} variant="outline">
        Read the ice
      </Button>
    </Panel>
  )
}

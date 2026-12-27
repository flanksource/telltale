targetScope = 'subscription'

metadata description = 'What a Telltale vault needs in this subscription. Made by "telltale vault azure init".'

@description('The resource group, which this makes.')
param resourceGroupName string

param location string

@description('How long nobody can delete the logs.')
@minValue(1)
@maxValue(146000)
param days int

@description('Unlocked first, since Azure does not make a locked one. Nobody can take back Locked.')
@allowed(['Unlocked', 'Locked'])
param retentionState string = 'Unlocked'

@description('What a machine has to prove before it gets the key: a Secure Key Release policy in base64url.')
param releasePolicy string

resource group 'Microsoft.Resources/resourceGroups@2024-03-01' = {
  name: resourceGroupName
  location: location
}

module vault 'azure-vault.bicep' = {
  scope: group
  name: 'telltale-vault'
  params: {
    location: location
    days: days
    retentionState: retentionState
    releasePolicy: releasePolicy
  }
}

// Who changed what in the subscription, such as the policy of the key.
resource activity 'Microsoft.Insights/diagnosticSettings@2021-05-01-preview' = {
  name: resourceGroupName
  properties: {
    storageAccountId: vault.outputs.storageAccount
    logs: [
      for category in ['Administrative', 'Security', 'Policy']: {
        category: category
        enabled: true
      }
    ]
  }
}

output tenant string = subscription().tenantId
output subscription string = subscription().subscriptionId
output resourceGroup string = group.name
output identity string = vault.outputs.identity
output observerIdentity string = vault.outputs.observerIdentity
output key string = vault.outputs.key
// Azure leaves a key that is there as it is, also when it was asked for another policy.
output releasePolicy string = vault.outputs.releasePolicy
output storageAccount string = vault.outputs.storageAccount
output canary string = vault.outputs.canary
output probe string = vault.outputs.probe

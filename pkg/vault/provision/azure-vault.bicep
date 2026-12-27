param location string
param days int
param retentionState string
param releasePolicy string

// Names of these are taken all over Azure.
var unique = uniqueString(subscription().subscriptionId, resourceGroup().name)

resource identity 'Microsoft.ManagedIdentity/userAssignedIdentities@2023-01-31' = {
  name: 'vault'
  location: location
}

resource observer 'Microsoft.ManagedIdentity/userAssignedIdentities@2023-01-31' = {
  name: 'observer'
  location: location
}

resource logs 'Microsoft.Storage/storageAccounts@2023-05-01' = {
  name: 'vault${unique}'
  location: location
  kind: 'StorageV2'
  sku: { name: 'Standard_LRS' }
  properties: {
    minimumTlsVersion: 'TLS1_2'
    supportsHttpsTrafficOnly: true
    allowBlobPublicAccess: false
    immutableStorageWithVersioning: {
      enabled: true
      immutabilityPolicy: {
        // Azure adds to its logs, and can't change what is there.
        allowProtectedAppendWrites: true
        immutabilityPeriodSinceCreationInDays: days
        state: retentionState
      }
    }
  }
}

resource vault 'Microsoft.KeyVault/vaults@2023-07-01' = {
  name: 'vault${unique}'
  location: location
  properties: {
    tenantId: subscription().tenantId
    sku: { family: 'A', name: 'premium' }
    enableRbacAuthorization: true
    enableSoftDelete: true
    softDeleteRetentionInDays: 90
    enablePurgeProtection: true
  }

  resource key 'keys' = {
    name: 'shares'
    properties: {
      kty: 'RSA-HSM'
      keySize: 3072
      // Key Vault itself never decrypts with it, so only a machine that it was
      // released to can.
      keyOps: ['encrypt', 'wrapKey', 'release']
      attributes: { enabled: true, exportable: true }
      release_policy: {
        contentType: 'application/json; version=1.0'
        data: releasePolicy
      }
    }
  }

  // Nobody has a reason to read this one, so a read is a break-in.
  resource canary 'secrets' = {
    name: 'backup-root-key'
    properties: { value: uniqueString(unique, 'backup-root-key') }
  }

  // Observers read this one, to see that the log shows it.
  resource probe 'secrets' = {
    name: 'probe'
    properties: { value: 'nothing' }
  }
}

resource audit 'Microsoft.Insights/diagnosticSettings@2021-05-01-preview' = {
  scope: vault
  name: 'telltale'
  properties: {
    storageAccountId: logs.id
    logs: [{ categoryGroup: 'audit', enabled: true }]
  }
}

func role(id string) string => subscriptionResourceId('Microsoft.Authorization/roleDefinitions', id)

var releaseUser = role('08bbd89e-9f13-488c-ac41-acfcb10c90ab') // Key Vault Crypto Service Release User
var reader = role('acdd72a7-3385-48ef-bd42-f606fba81ae7')
var keyVaultReader = role('21090545-7ca7-4776-b22c-e363652d74d2')
var secretsUser = role('4633458b-17de-408a-b874-0445c86b69e6') // Key Vault Secrets User
var blobReader = role('2a2b9908-6ea1-4ae2-8e65-a410df84e7d1') // Storage Blob Data Reader

resource vaultReleases 'Microsoft.Authorization/roleAssignments@2022-04-01' = {
  scope: vault::key
  name: guid(vault::key.id, identity.id, releaseUser)
  properties: { roleDefinitionId: releaseUser, principalId: identity.properties.principalId, principalType: 'ServicePrincipal' }
}

resource observerReads 'Microsoft.Authorization/roleAssignments@2022-04-01' = {
  name: guid(resourceGroup().id, observer.id, reader)
  properties: { roleDefinitionId: reader, principalId: observer.properties.principalId, principalType: 'ServicePrincipal' }
}

resource observerReadsKeys 'Microsoft.Authorization/roleAssignments@2022-04-01' = {
  scope: vault
  name: guid(vault.id, observer.id, keyVaultReader)
  properties: { roleDefinitionId: keyVaultReader, principalId: observer.properties.principalId, principalType: 'ServicePrincipal' }
}

resource observerProbes 'Microsoft.Authorization/roleAssignments@2022-04-01' = {
  scope: vault::probe
  name: guid(vault::probe.id, observer.id, secretsUser)
  properties: { roleDefinitionId: secretsUser, principalId: observer.properties.principalId, principalType: 'ServicePrincipal' }
}

resource observerReadsLogs 'Microsoft.Authorization/roleAssignments@2022-04-01' = {
  scope: logs
  name: guid(logs.id, observer.id, blobReader)
  properties: { roleDefinitionId: blobReader, principalId: observer.properties.principalId, principalType: 'ServicePrincipal' }
}

output identity string = identity.id
output observerIdentity string = observer.id
output key string = vault::key.properties.keyUri
output releasePolicy string = vault::key.properties.release_policy.data
output storageAccount string = logs.id
output canary string = vault::canary.id
output probe string = vault::probe.id

# Traceability

Intent capability → spec section → tests. Rows are added by the item that
implements the capability; `—` means not yet implemented.

| Intent capability | Spec | Tests |
|---|---|---|
| Operator sets defaults for IMAP and SMTP | §4 | `TestDefaults`, `TestLoadMinimalFile`, `TestValidateTable` |
| Operator decides whether users may enter their own servers | §4, §6.3 | `TestEnvOverrides`, `TestValidateTable`, `TestPolicy` |
| Operator sets attachment limit and session/cache lifetimes | §4 | `TestDefaults`, `TestEnvOverrides`, `TestValidateTable` |
| Operator lists trusted proxies | §4, §5.4 | `TestValidateTable` (`trusted_proxies` hostname rejected) |
| Operator keeps the data directory | §4, §9.1 | `TestDefaults`, `TestValidateTable` |
| Extra CA bundle for mail servers | §4, §6.2 | `TestLoadFullFile`, `TestNewTrust`, `TestImplicitTLS`, `TestUnknownCA` |
| Effective config logged once, secrets masked | §17 | `TestLogStartupMasksSecrets`, `TestMaskFunction`, `TestP2NoCredentialCanaryInConfigLog` |
| Custom servers may not reach private networks | §6.3 | `TestIsGlobal`, `TestRefusalUniformity`, `TestPolicy`, `TestRefusedNeverContactsServer` |
| Data directory holds velo.db and per-user state | §9.1 | `TestPathsLayout`, `TestOpenCreatesPrivateBase`, `TestOpenDSNEscaping` |
| User input never forms a path (`users/<hash>/`) | §9.1 | `TestUserKeyHashStable`, `TestUserKeyHashSeparation`, `TestParseUserHashRejectsTraversal`, `TestEnsureUserDirRefusesForgedHash` |
| Settings, sessions and senders persist | §9.1, §17 | `TestOpenIdempotent`, `TestMigrateForwardKeepsData`, `TestSessionRoundTrip`, `TestSettingsSaveAndMerge` |
| First start creates the server secret | §17 | `TestEnsureSecretCreatesOnce`, `TestEnsureSecretPersists`, `TestEnsureSecretConcurrent` |
| Settings are a user's own: defaults, overrides, isolation | §8.1, §12.3, §13.3, §15.6, §15.7 | `TestSettingsDefaults`, `TestSettingsSaveAndMerge`, `TestSettingsRejectsInvalidEnums`, `TestSettingsPerUser` |
| Users never see each other (P4) | §5.1, §9.1, §16 | `TestSessionsArePerUser`, `TestFolderRolesPerUser`, `TestImageSendersPerUser`, `TestDeleteUserCascades` |
| Logs carry only the user-key hash (P2/P4) | §16 | `TestP2NoSecretCanaryInLogs` |

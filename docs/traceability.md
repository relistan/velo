# Traceability

Intent capability → spec section → tests. Rows are added by the item that
implements the capability; `—` means not yet implemented.

| Intent capability | Spec | Tests |
|---|---|---|
| Operator sets defaults for IMAP and SMTP | §4 | `TestDefaults`, `TestLoadMinimalFile`, `TestValidateTable` |
| Operator decides whether users may enter their own servers | §4, §6.3 | `TestEnvOverrides`, `TestValidateTable`, `TestPolicy` |
| Operator sets attachment limit and session/cache lifetimes | §4 | `TestDefaults`, `TestEnvOverrides`, `TestValidateTable` |
| Operator lists trusted proxies | §4, §5.4 | `TestValidateTable` (`trusted_proxies` hostname rejected), `TestParseTrustedProxies` |
| Operator keeps the data directory | §4, §9.1 | `TestDefaults`, `TestValidateTable` |
| Extra CA bundle for mail servers | §4, §6.2 | `TestLoadFullFile`, `TestNewTrust`, `TestImplicitTLS`, `TestUnknownCA` |
| Effective config logged once, secrets masked | §17 | `TestLogStartupMasksSecrets`, `TestMaskFunction`, `TestP2NoCredentialCanaryInConfigLog` |
| Custom servers may not reach private networks | §6.3 | `TestIsGlobal`, `TestRefusalUniformity`, `TestPolicy`, `TestRefusedNeverContactsServer` |
| Data directory holds velo.db and per-user state | §9.1 | `TestPathsLayout`, `TestOpenCreatesPrivateBase`, `TestOpenDSNEscaping` |
| User input never forms a path (`users/<hash>/`) | §9.1 | `TestUserKeyHashStable`, `TestUserKeyHashSeparation`, `TestParseUserHashRejectsTraversal`, `TestEnsureUserDirRefusesForgedHash` |
| Settings, sessions and senders persist | §9.1, §17 | `TestOpenIdempotent`, `TestMigrateForwardKeepsData`, `TestSessionRoundTrip`, `TestSettingsSaveAndMerge` |
| First start creates the server secret | §17 | `TestEnsureSecretCreatesOnce`, `TestEnsureSecretPersists`, `TestEnsureSecretConcurrent` |
| Settings are a user's own: defaults, overrides, isolation | §8.1, §12.3, §13.3, §15.6, §15.7 | `TestSettingsDefaults`, `TestSettingsSaveAndMerge`, `TestSettingsRejectsInvalidEnums`, `TestSettingsPerUser` |
| Users never see each other (P4) | §5.1, §9.1, §16 | `TestSessionsArePerUser`, `TestFolderRolesPerUser`, `TestImageSendersPerUser`, `TestDeleteUserCascades`, `TestSignOutOthers` |
| Logs carry only the user-key hash (P2/P4) | §16 | `TestP2NoSecretCanaryInLogs`, `TestP2NoPasswordCanary` |
| Credentials recoverable only with the browser's cookie (P2) | §5.2 | `TestSealOpenRoundTrip`, `TestOpenRejects`, `TestCookieRoundTrip`, `TestAuthenticate`, `TestP2NoPasswordCanary` |
| Database without a cookie yields no password; cookie without the database yields none | §5.2 | `TestStartWritesSealedRow`, `TestAuthenticateOpaqueFailures`, `TestP2NoPasswordCanary` |
| A stolen ciphertext cannot move between rows or purposes | §5.2, §5.6 | `TestOpenRejects` (another key, another user, swapped purpose) |
| Sessions slide: remember by `session_days`, otherwise `session_idle_hours` | §5.3 | `TestNonRememberSlides`, `TestRememberRefreshesAt24h`, `TestRememberExpiresAtSessionDays` |
| Cookie attributes and Max-Age follow `public_url` and remember | §5.3 | `TestStartWritesSealedRow`, `TestStartRememberCookie`, `TestStartSecureFollowsConfig` |
| Sign out one session; sign out of all others | §5.5 | `TestSignOut`, `TestSignOutOthers` |
| Brute-force limits: account, IP failures and request window | §5.4 | `TestAccountFailureThreshold`, `TestIPFailureThreshold`, `TestRequestWindow`, `TestRefuseIsOpaque`, `TestSucceededClears`, `TestSweep`, `TestLimiterConcurrent` |
| Client IP from the connection or, via a trusted proxy, `X-Forwarded-For` | §5.4 | `TestClientIPPeerWithoutHeader`, `TestClientIPIgnoresHeaderFromUntrustedPeer`, `TestClientIPHonoursHeaderFromTrustedPeer`, `TestClientIPRightToLeftSkipsTrusted`, `TestParseTrustedProxies` |

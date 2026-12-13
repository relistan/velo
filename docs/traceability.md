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
| Sign-in checks IMAP end to end, upserts the user and sets the cookie | §5.1, §5.2 | `TestSignInSuccess`, `TestSignInReusesUser`, `TestSignInHandlerSuccess`, `TestSignInSeparateSMTPPassword` |
| Any credential refusal is one opaque message | §5.1.5, §5.4 | `TestSignInWrongPassword`, `TestSignInScriptedRefusal`, `TestClassify`, `TestSignInGoldens/wrong_credentials` |
| Connection, TLS, STARTTLS and capability failures are specific, never credential | §5.1.5, §6.1, §6.4 | `TestSignInCapabilityGate`, `TestSignInNoSTARTTLSNotCredential`, `TestSignInTimeout`, `TestClassify`, `TestNoAuthBeforeTrust`, `TestUntrustedCertNoAuth` |
| Required capabilities: IMAP4rev1/rev2 and MOVE or UIDPLUS | §6.4 | `TestCheckRequired`, `TestFromRaw`, `TestFromRawRev2Implies`, `TestFromRawUIDPLUSOnly`, `TestImapContractIntegration` |
| Custom servers refused unless allowed; user servers dialed untrusted | §6.3 | `TestSignInCustomServersDisabled`, `TestSignInCustomServersEnabled`, `TestSignInInvalidRequest` |
| Connect + secure + LOGIN completes inside the 15 s budget | §5.1.3 | `TestSignInTimeout`, `TestSignInTimeoutBeforeDial` |
| Sign-in is rate-limited by account, IP failures and request window | §5.4 | `TestSignInRateLimited`, `TestSignInWrongPassword`, `TestSignInFailureDoesNotLockOnCapabilityError` |
| No authentication before TLS; fakes held by a contract suite | §6.1, §5.1 | `TestNoAuthBeforeTrust`, `TestFakeMailServerContract`, `TestImapContractIntegration`, `TestImapStartTLSContract` |
| Sign-in password never in logs, responses or the store (P2) | §5.2, §16 | `TestSignInNoCanaryLeak` |
| Sign-in page: fields, Advanced servers, remember, validation | §5.1, §5.6, §15.1 | `SignInPage structure`, `SignInPage validation`, `SignInPage submit`, `SignInPage Advanced` (vitest) |
| Sign-in failures show the server's own message; the form stays usable | §5.1.5, §14.1 | `SignInPage failures` (vitest) |
| Sign-in password never in a URL, network call or log line (P2, client half) | §5.2, §16 | `SignInPage failures > keeps the password out of recorded URLs…`, `HttpApiClient.signIn > never puts a credential in the request URL` |
| Advanced offers only tls/starttls, never plaintext | §4, §6.1 | `SignInPage Advanced > offers only tls and starttls, never none` |
| SRV prefill on opening Advanced, never clobbering a typed field | §5.1.2 | `SignInPage discover` (vitest), `TestLookupPrefersImplicitTLS`, `TestLookupFallsBackToStartTLS` |
| `GET /api/discover` answers endpoints or nulls, never distinguishes domains | §14.2 | `TestDiscoverHandlerFound`, `TestDiscoverHandlerUnknownEqualsNoRecords`, `TestDiscoverHandlerEmptyIs200`, `TestDiscoverGoldens` |
| Discover is rate-limited per IP under the sign-in request window | §5.4 | `TestDiscoverHandlerRateLimited`, `TestAdmitRequest` |
| RFC 6186 preference: implicit TLS before STARTTLS, deterministic | §5.1.2, §6.1 | `TestLookupPrefersImplicitTLS`, `TestLookupDeterministicPriority`, `TestLookupPriorityBeforeWeight` |
| FakeApi held to the server by golden files | §5.3, §6.2 | `FakeApi matches the sign-in goldens`, `FakeApi matches the discover goldens` |
| App-shell JavaScript within the §15.10 budget | §15.10 | `measure`, `formatSize` (vitest), the build-time `velo:bundle-size` hook |
| Web unit tier runs under a speed budget | §7, §12.3 | `summarize`, `formatReport` (vitest), `TestBudgetReporter` |
| Tests never reach the network | §10 | `network guard` (vitest) |
| Operator runs one binary: config, store, edge, graceful shutdown | §17, §20 | `TestNewServerTLSOff`, `TestNewServerTLSCertPair`, `TestNewServerTLSMissingFile`, `TestNewServerTLSACME`, `TestEdgePolicy`, `TestServeWholeProcess`, `TestServeSIGTERM` |
| Effective config logged once start-up, env read only in main | §4, §17 | `TestLogStartupMasksSecrets`, `TestServeWholeProcess` (child logs to stdout) |
| HTTP responses carry the §16 security headers; HSTS only under HTTPS | §16 | `TestSecurityHeaders` |
| State-changing API needs `X-Velo` and a matching `Origin`; GET/HEAD exempt | §5.3 | `TestCSRFMatrix`, `TestServeWholeProcess/csrf_refusal` |
| API bodies capped at 1 MiB → `413 request_too_large` | §16 | `TestBodyCap` |
| Unknown `/api/` is a JSON 404; wrong method a JSON 405 | §14.1 | `TestRoutes`, `TestUnknownAPIEnvelopeIsJSON` |
| Every other path serves the SPA shell, with the bootstrap injected | §14.1 | `TestShellFallback`, `TestShellEscapedBootstrap`, `TestServeWholeProcess/spa_shell_fallback`, `readBootstrap` (vitest) |
| Unbuilt assets are a 503, never a panic | §14.1 | `TestMissingShellIs503`, `TestFSIsReadable` |
| Hashed assets are long-lived and immutable; a missing asset is 404 | §15.10 | `TestAssets`, `TestServeWholeProcess/asset_caching` |
| The request log never records the query string | §16 | `TestRequestLogOmitsQuery` |
| `listen` port 0 picks a free port; TLS port equality applies only to real ports | §4.1 | `TestValidateTable` (`listen port zero passes`, `tls with port zero listen passes`) |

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
| The cache is disposable: a stale, foreign or corrupt file is rebuilt; velo.db is untouched | §9.1, §9.2, P1 | `TestOpenCacheCreatesSchema`, `TestOpenCacheRebuildsOnVersionMismatch`, `TestOpenCacheRebuildsOnDroppedTable`, `TestOpenCacheRebuildsNonSQLite`, `TestOpenCacheReportsTransientOpenError`, `TestIsCacheCorruptionClassifies`, `TestCacheDisposable` |
| Folders, rows and cascades persist; deleting a folder drops its messages, bodies, parts and FTS rows | §9.2 | `TestAccessorsRoundTrip`, `TestFTSFolderDeleteCascades`, `TestFTSMessageDeleteRemovesRows` |
| The FTS index tracks headers and body text (diacritic folding), never stale | §9.2 | `TestFTSHeadersSearchable`, `TestFTSBodyAddRemove`, `TestFTSResubjectRemovesStaleTerm`, `TestFTSRebuildFromSource`, `TestFTSMalformedRecipientsTolerated` |
| Bodies are evicted oldest-first to the byte cap; headers, threads and parts survive | §9.2 | `TestEvictBodiesOldestFirst`, `TestEvictBodiesCountsMime`, `TestEvictBodiesUnderCapIsNoOp` |
| An idle cache is swept by `cache_idle_days`; uploads/ and velo.db survive | §9.5 | `TestSweepCachesRemovesIdle`, `TestSweepCachesKeepsJustBeforeCutoff`, `TestSweepCachesSkipsInUse`, `TestSweepCachesSkipsUndatable`, `TestSweepCachesIdempotent`, `TestSweepCachesSkipsNonHashNames` |
| An identity is adopted across a `[[user_migration]]` host/port move; settings carried, old cache gone | §9.1 | `TestMigrateUserAdoptsSettings`, `TestMigrateUserDoesNotClobber`, `TestMigrateUserUnknownFromIsNoOp`, `TestMigrateUserRefusesUsernameChange`, `TestSignInMigratesUser` |
| First start creates the server secret | §17 | `TestEnsureSecretCreatesOnce`, `TestEnsureSecretPersists`, `TestEnsureSecretConcurrent` |
| Settings are a user's own: defaults, overrides, isolation | §8.1, §12.3, §13.3, §15.6, §15.7 | `TestSettingsDefaults`, `TestSettingsSaveAndMerge`, `TestSettingsRejectsInvalidEnums`, `TestSettingsPerUser` |
| Users never see each other (P4) | §5.1, §9.1, §16 | `TestSessionsArePerUser`, `TestFolderRolesPerUser`, `TestImageSendersPerUser`, `TestDeleteUserCascades`, `TestSignOutOthers` |
| Logs carry only the user-key hash (P2/P4) | §16 | `TestP2NoSecretCanaryInLogs`, `TestP2NoPasswordCanary`, `TestCacheP2NoCanaryInLogs` |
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
| Custom servers refused unless allowed; user servers dialed untrusted | §6.3 | `TestSignInCustomServersDisabled`, `TestSignInCustomServersEnabled`, `TestStartParamsTrustFollowsEvent`, `TestSignInInvalidRequest` |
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
| At most three IMAP connections per user in fixed lanes; no fourth | §6.5 | `TestPoolDialsEachLaneOnce`, `TestPoolNeverOpensAFourthConnection`, `TestPoolLaneIsExclusive` |
| A dropped lane redials on the next acquire; Close drains all | §6.5 | `TestPoolRedialAfterPoison`, `TestPoolCloseClosesAllLanes` |
| First acquire logs in and gates capabilities; auth refusal ends the lane | §6.4, §5.5 | `TestPoolLoginFailureIsErrAuthFailed`, `TestPoolCheckRequiredBeforeLease` |
| The imapc wrapper is the only IMAP surface; fakes held by a mailbox contract | §3, §5.3 | `TestFakeMailboxContract`, `TestFakeMailboxContractUIDPLUSFallback`, `TestImapMailboxContract`, `TestImapMailboxContractUIDPLUSFallback` |
| LIST/STATUS/SELECT report folders, UIDVALIDITY, UIDNEXT and EXISTS | §8 | `TestFakeMailboxContract/list_…`, `…/select_…`, `…/uidvalidity_changes_when_a_folder_is_deleted_and_recreated` |
| FETCH returns envelope, flags, MODSEQ, size and body structure; body bytes on request | §8, §10 | `…/fetch_returns_headers_flags_and_modseq`, `…/fetch_body_returns_raw_bytes` |
| STORE, SEARCH, APPEND and UID EXPUNGE behave on a shared mailbox | §8, §9 | `…/store_sets_and_removes_flags`, `…/search_finds_messages_by_flag`, `…/append_returns_a_uid`, `…/uid_expunge_affects_exactly_the_given_uids` |
| MOVE and the UIDPLUS fallback leave other \Deleted mail untouched (P1); COPYUID gives the new UID | §6.4, §9 | `…/move_leaves_unrelated_deleted_mail_untouched`, `TestImapMailboxContractUIDPLUSFallback` |
| CHANGEDSINCE returns exactly the changed flags | §9.3 | `…/changedsince_returns_exactly_the_changed_flags` |
| IDLE reports a message appended by another client; Close joins it | §6.5, §9.3 | `…/idle_reports_a_message_appended_by_another_client`, `TestRealConnIdleCloseJoins`, `TestIdleStopThenClose` |
| A server NO is a sentinel, a disconnect a transport error; no server text escapes | §5.1.5, §6.4 | `TestMapError`, `…/scripted_NO_becomes_ErrServerRefused`, `…/mid-command_disconnect_is_a_transport_error` |
| Conversations group as Gmail users expect: replies join their parent, a subject change splits, a missing `Message-ID` gets a synthetic one | §10 | `TestCorpus` (`plain_chain`, `subject_change_split`, `missing_message_id_distinct`, `deep_chain_with_references`, `two_branches_one_thread`), `TestSyntheticMessageID`, `TestAssignCreatesThenJoinsByReference`, `TestAssignSubjectMismatchStartsNew` |
| Threading fixes the prefix list and normalizes subjects deterministically | §10 | `TestNormalizeSubject`, `TestNormalizeSubjectIdempotent`, `TestCorpus` (`prefix-*`, `refless-*`, `listtag-*`, `whitespace_and_case`) |
| References merge into the older conversation; two references with one subject merge | §10 | `TestAssignMergesIntoOlderThread`, `TestAssignMergeWinsByOlderRegardlessOfRefOrder`, `TestCorpus` (`merge_two_refs_same_subject`, `merge_winner_is_older_by_ref_order`) |
| A conversation holds at most 100 messages; the 101st starts a new one, but a duplicate copy of a known message joins even at the cap | §10 | `TestRuleSixCapSplitsAtHundred`, `TestDuplicateCopyJoinsAtCap`, `TestDuplicateCopyIsNotCounted`, `TestCorpus` (`chain-100`, `chain-101`, `chain-201`, `duplicate_root_copy_at_cap`, `duplicate_midthread_copy_at_cap`), `TestSplitDoesNotStealParent` |
| A reference-less reply joins by subject and participant within 14 days, ties going to the larger id | §10 | `TestRuleFiveJoinsAndWindow`, `TestRuleFiveRequiresSharedParticipant`, `TestRuleFiveForwardDoesNotJoin`, `TestCorpus` (`window-*`, `rule5_no_shared_participant`, `rule5_newest_of_two`, `rule5_tie_break_larger_id`) |
| All reference ids are recorded first seen wins, so an early reply finds its parent and a split never steals the parent's id | §10 | `TestRefsFirstSeenWins`, `TestSplitDoesNotStealParent`, `TestIndexApplyFirstSeenWins`, `TestCorpus` (`out_of_order_reply_first`, `duplicate_message_id_two_folders`, `duplicate_root_copy_at_cap`) |
| Conversation keys are fixed at creation, stable across merges and late parents; a merged-away root resolves to the winner | §10, §14.1 | `TestKeysStableAcrossMergeAndLateParent`, `TestKeyEncoding`, `TestIndexMergeRepointsRefs`, `TestPropertyReplyDAG` |
| Threading is pure: no clock, no store, reproducible output | §2, §10 | `TestAssignIsDeterministic`, `TestPropertyReplyDAG`, `TestCorpusIsCapped` |
| One account worker per user owns the cache writer and IMAP pool; duplicate starts coalesce | §7 | `TestManagerStartsOneWorker`, `TestNewAppWiresWorkers` |
| A worker stops ten minutes after its last activity, extended by a touch | §7 | `TestWorkerStopsAfterTenIdleMinutes` |
| Transport and server-NO failures retry with backoff 1 s doubling to 60 s, reset on success | §7 | `TestWorkerBackoffRetries`, `TestWorkerBackoffResetsOnSuccess`, `TestWorkerBackoffDoubles`, `TestNextBackoffCaps` |
| An auth refusal is the only fatal class: sessions end once and the worker stops | §5.5, §7 | `TestAuthFailureEndsSessionsOnce` |
| The worker holds the decrypted password in memory only; the event redacts it (P2) | §5.2, §16 | `TestSignInEventStringRedactsPassword`, `TestNoPasswordCanary`, `TestPasswordFuncErrorStopsWorker` |
| Folder sync upserts LIST + STATUS into cache.folders with UIDVALIDITY and counters | §9.3 | `TestSyncFoldersPopulatesCache`, `TestSyncTouchesCache` |
| Roles come from SPECIAL-USE, then name, with overrides winning and one folder per role | §8.1 | `TestAssignRoles`, `TestSyncAppliesRoleOverrides`, `TestSyncNoSpecialUseCapabilityStillAssignsByNames`, `TestRoleConstantsMatchStore` |
| Folder hierarchy is derived from the server delimiter; parent ids never dangle | §8.1 | `TestSplitParent`, `TestSyncDerivesHierarchy`, `TestSyncKeepsChildWhenParentVanishes` |
| Vanished folders are removed only after a successful LIST, leaf-first, cascading their messages | §9.3 | `TestSyncRemovesVanishedFolders`, `TestFailedListLeavesCacheUntouched`, `TestSyncRemovesVanishedLeafFirst` |
| A surviving child is promoted to top-level (not cascade-deleted) when its parent vanishes | §9.3 | `TestSyncKeepsChildWhenParentVanishes` |
| A STATUS refusal on one folder is tolerated without aborting the pass | §9.3 | `TestSyncToleratesStatusRefusal` |
| A UIDVALIDITY change drops that folder's messages and re-ingests it, keeping threads/refs so keys stay stable and counts do not drift | §9.3 step 2, §10 P5 | `TestSyncUIDValidityBumpReingests`, `TestDropFolderMessagesKeepsThreads` |
| A dropped folder's messages have their address counters reversed (UIDVALIDITY bump or a vanished folder), so a re-ingest neither doubles nor negates sent/recv counts | §12.4, §12.5 | `TestDropFolderMessagesReversesAddressCounters`, `TestDropFolderSentCopyKeepsRecipientsCredited`, `TestDeleteFolderReversesAddressCounters`, `TestSyncUIDValidityBumpKeepsAddressCounters`, `TestSyncUIDValidityBumpSentCopyKeepsCounters`, `TestSyncVanishedFolderThenRelistedKeepsCounters` |
| New headers are fetched newest-first in windows, threaded and stored atomically with parts and address counters | §9.3 step 4, §10 | `TestSyncIngestsHeadersAndThreads`, `TestSyncThreadsOutOfOrderReply`, `TestSyncDerivesAttachmentParts`, `TestIngestFirstWinsRefsAndMerge` |
| First sign-in fetches Inbox headers before other folders, then role folders, then the rest | §9.3 ordering | `TestInboxFirstOrdering` |
| A duplicate copy of one Message-ID in a second folder joins the conversation and is counted once | §10 (last para), §9.2 | `TestSyncDuplicateCopyJoinsWithoutDoubleCounting`, `TestIngestCountsAMessageOnce`, `TestIngestRefetchIsNotNew` |
| A re-ingest that asks to create a thread whose key survived a drop reuses the existing thread rather than failing the UNIQUE(key) insert | §10 P5 | `TestIngestNewThreadReusesKeyAfterDrop` |
| A second sync on unchanged mail re-ingests nothing and does not double address counters | §9.3 | `TestSyncSecondPassIsNoOp` |
| New mail after a completed sync is picked up (highest-cached-UID cursor, not uidnext) | §9.3 step 4 | `TestSyncFetchesNewMailAfterFirstPass` |
| Backfill advances newest→oldest within a pass until each folder is complete | §9.3 step 5 | `TestSyncBackfillAdvances` |
| Received addresses exclude junk/trash; sent addresses count only in the sent folder; a copy in All Mail does not flip either; display names are carried through | §12.4, §12.5 | `TestIngestAddressRoles`, `TestIngestAddressNames`, `TestSyncSentCopyInAllMailCountsSent`, `TestSyncJunkCopyInAllMailNotReceived` |
| Threading grouping, first-wins and merge survive persistence (010 corpus re-run against the store-backed index) | §10 | `TestCorpusStore_chain_101`, `TestCorpusStore_duplicate_root_copy_at_cap`, `TestCorpusStoreSmallShard0`–`7`, `TestNewestThreadBySubjectParticipant` |
| The References header is fetched over the wire (absent tolerated); Content-IDs and attachment metadata come from BODYSTRUCTURE | §9.3, §10 rule 1 | `…/fetch_returns_the_references_header`, `…/fetch_tolerates_an_absent_references_header`, `TestSyncDerivesAttachmentParts` |
| A per-folder SELECT refusal is tolerated; a transport error aborts the pass and retries | §9.3, §7 | `TestSyncToleratesSelectRefusal`, `TestSyncTransportErrorAbortsAndRetries` |
| A session cookie resolves to a user at the API edge; a missing/expired/wrong-key cookie is one opaque 401 signed_out; a re-minted remember cookie is set; the first request starts/touches the worker | §5.3, §7, §14.1 | `TestSessionAuthGate`, `TestRemintedCookieIsSet`, `TestThreadsBadViewIs400` |
| Folders are listed with id, name, parent, role, counts and the tree delimiter, deterministically ordered | §8.1, §14.2 | `TestFoldersEndpointShape`, `TestFoldersListGolden` |
| Conversations or (view off) message rows honour the §8.3 views, with spam/trash excluded from aggregates, newest-first, paginated | §8.3, §14.2 | `TestListThreadsViewsSelectTheRightConversations`, `TestListThreadsDisplaySetExcludesSpamTrash`, `TestListMessagesConversationOff`, `TestListThreadsPagination`, `TestThreadsInboxPage`, `TestThreadsInboxGolden` |
| A bad view/size is 400 invalid_request | §8.3, §14.1 | `TestThreadsBadViewIs400`, `TestClampPage` |
| Folders are created, renamed-moved and deleted on the server through the worker, with the cache updated in place | §8.2, §7 | `TestCreateFolderReachesServerAndCache`, `TestRenameFolderRewritesCacheInPlace`, `TestFolderCreateEndpoint`, `TestFolderCreateGolden` |
| A delete refuses a non-empty folder (unless force) and a folder with children; duplicate create, unknown id and server refusal map to the closed codes | §8.2, §14.1 | `TestDeleteFolderRefusesNonEmpty`, `TestDeleteFolderRefusesChildren`, `TestCreateFolderDuplicateRefused`, `TestFolderDeleteRefusals`, `TestFolderDeleteRefusedGolden` |
| A rename rewrites the subtree in place, leaving messages, threads and counters intact; a stale name is refused | §8.2 | `TestRenameFolderRewritesSubtree`, `TestRenameFolderRefusesStaleName`, `TestCountChildAndMessageFolders` |
| State-changing folder requests require the §5.3 CSRF header pair; auth runs at the edge | §5.3 | `TestFolderMutationsRequireCSRF` |
| The user's IMAP connection mode is stored (velo.db v2) and refreshed on re-sign-in; the worker reconnects with it | §9.1 | `TestUpsertUserConnectionRefreshesMode`, `TestMigrationV2BackfillsConnectionMode` |
| An API read opens the cache read-only: a missing cache is 503 syncing, never a write or a rebuild | §7, §9.2 | `TestOpenCacheReadNeverWritesOrRebuilds` |
| Folder create/rename/delete map to CREATE/RENAME/DELETE, with duplicate/missing-source refusals as sentinels | §8.2 | `…/create_then_list_shows_the_new_mailbox`, `…/duplicate_create_is_ErrFolderExists`, `…/rename_succeeds_and_moves_the_name`, `…/rename_of_a_missing_source_is_ErrFolderNotFound`, `…/delete_removes_the_mailbox`, `…/delete_of_a_missing_mailbox_is_ErrFolderNotFound` |
| A folder mutation submitted with no worker starts one on demand; a cancelled request does not block | §7 | `TestSubmitStartsWorkerOnDemand`, `TestSubmitContextCancelled` |
| FakeApi is held to the folder/thread/mutation goldens | §5.3, §6.2 | `FakeApi matches the folder-list goldens`, `FakeApi matches the thread-list goldens`, `FakeApi matches the folder-mutation goldens` |
| `GET /api/session` returns the signed-in user and the whole of `store.Settings`, no secret fields; signed out is one opaque 401; the first request starts/touches the worker | §14.2 | `TestSessionEndpointShape`, `TestSessionSignedOut`, `TestSessionStartsWorker`, `TestSessionGolden`, `TestRoutes` |
| The shell bootstrap carries a `signedIn` hint (cookie presence only), HTML-escaped | §14.1 | `TestShellFallback`, `TestShellSignedInHint`, `readBootstrap` (vitest) |
| Routes: every §15.2 role view, `/folder/<encoded full name>`, an optional `/p<N>` and trailing thread key; unknown/malformed → inbox; `/` → `/inbox` | §15.2 | `parseRoute`, `formatRoute`, `normalizePath` (vitest) |
| The signed-in shell renders the top bar, role-view navigation with Inbox-unread/Drafts-total counts and the parentId folder tree; Back is instant from the in-memory cache | §15.1, §15.2 | `createShellStore` (vitest), `Shell chrome`, `Shell lifecycle` (vitest) |
| The list renders conversation or (view off) message rows from the session setting, with participants (the user's own address shown as "me"), subject, snippet, folder chips, attachment marker, a clock+locale+time-zone date and unread emphasis; text is never HTML | §15.3, §15.8 | `Message list` (`substitutes "me"…`, `leaves a thread without…`) (vitest), `formatListDate`, `formatCount` (vitest) |
| Pagination shows "1–50 of 2,345" with ‹ › disabled at the ends, navigates by URL both directions, and keeps a way back from a page past the end | §15.2, §14.2 | `pageRange` (vitest), `Pagination` (`on next`, `on previous`, `past the end`) (vitest) |
| A 401 on any shell call collapses to sign-in once; a 503 syncing shows a notice with retry; an unknown folder shows the empty state (no invalid request); a stale response for route A never overwrites route B | §7, §14.1 | `createShellStore` (`out-of-order`, `stale response for route A`, `unknown folder`), `Shell lifecycle` (vitest) |
| FakeApi is held to the session golden | §5.3, §6.2 | `FakeApi matches the session golden` (vitest) |

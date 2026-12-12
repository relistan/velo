# Traceability

Intent capability → spec section → tests. Rows are added by the item that
implements the capability; `—` means not yet implemented.

| Intent capability | Spec | Tests |
|---|---|---|
| Operator sets defaults for IMAP and SMTP | §4 | `TestDefaults`, `TestLoadMinimalFile`, `TestValidateTable` |
| Operator decides whether users may enter their own servers | §4, §6.3 | `TestEnvOverrides`, `TestValidateTable` (config surface only; netguard is 003) |
| Operator sets attachment limit and session/cache lifetimes | §4 | `TestDefaults`, `TestEnvOverrides`, `TestValidateTable` |
| Operator lists trusted proxies | §4, §5.4 | `TestValidateTable` (`trusted_proxies` hostname rejected) |
| Operator keeps the data directory | §4, §9.1 | `TestDefaults`, `TestValidateTable` |
| Extra CA bundle for mail servers | §4, §6.2 | `TestLoadFullFile` (decoded; trust pool is 003) |
| Effective config logged once, secrets masked | §17 | `TestLogStartupMasksSecrets`, `TestMaskFunction`, `TestP2NoCredentialCanaryInConfigLog` |
| Custom servers may not reach private networks | §6.3 | — (netguard, 003) |

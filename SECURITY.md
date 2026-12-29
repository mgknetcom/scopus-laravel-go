# Security policy

## Reporting a vulnerability

Please do not open a public issue for a security problem. Report it privately
through GitHub instead:
[Security advisories > Report a vulnerability](https://github.com/mgknetcom/scopus-laravel-go/security/advisories/new).

Include the affected version, a description, and steps to reproduce if you
can. You will get an answer as soon as possible, and a fix is released as a
new patch version.

## Supported versions

Only the latest released version receives security fixes.

## Credentials

The package never logs the Scopus API key or the institution token, never
puts them in URLs, error messages or cache keys, and ships no credentials.
Never paste a real key into an issue, a test or a fixture.

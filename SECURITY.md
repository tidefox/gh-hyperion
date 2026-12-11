# Security

## Reporting a vulnerability

Report it privately through GitHub: the **Security** tab of this repository, then **Report a
vulnerability**. Please do not open a public issue or pull request, or describe the problem in
a commit message.

Include what is affected, how to reproduce it, and what an attacker could do. This is a
one-maintainer project: expect an acknowledgement within a week, and a fix or a plan soon
after. You will be credited in the advisory unless you ask not to be.

## Supported versions

Only the latest commit on `main` is supported until the first release.

## Scope

Hyperion runs coding agents with access to a repository and its CI. Of most interest: ways for
untrusted input (issues, pull requests, comments, fork code) to steer an agent or reach a
token; ways for an agent to get past a gate or a required check; secrets leaking into commits,
logs or the journal.

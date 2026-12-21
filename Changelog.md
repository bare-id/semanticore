# Changelog

## Version v0.14.1 (2026-12-21)

### Fixes

- **deps:** update module github.com/go-git/go-git/v5 to v5.19.5 (#41) (54efc778)

### Chores and tidying

- **deps:** update marocchino/sticky-pull-request-comment action to v4.0.2 (#40) (76cb454c)
- **deps:** update to golang 1.27.5 (#43) (66f3a8ef)
- **deps:** update golangci/golangci-lint-action action to v10 (#42) (e5ff9faa)
- **deps:** update marocchino/sticky-pull-request-comment action to v4 (#38) (aecd5b52)
- **deps:** update dependency golangci/golangci-lint to v2.16.0 (#36) (7daf92c8)
- **deps:** update module github.com/golangci/golangci-lint/v2 to v2.16.0 (#37) (f19bd7ee)

## Version v0.14.0 (2026-12-06)

### Features

- auto-merge release MR when change label is within threshold (#34) (d7428ece)

## Version v0.13.1 (2026-12-05)

### Fixes

- add logs for errors during commit walks (#32) (936d01c5)

## Version v0.13.0 (2026-12-03)

### Features

- split tag and release creation for gated CI pipelines (#10) (94266ce6)

### Fixes

- **changelog:** adjust changelog change laben embedding to use label formatting (#31) (09ec4ccb)
- **deps:** update module github.com/go-git/go-git/v5 to v5.19.4 (#29) (f2a62d52)

## Version v0.12.1 (2026-11-23)

### Documentation

- extend ticket output to also reference change labels when configured (32383b57)

### Chores and tidying

- **deps:** update github artifact actions (#28) (1e43709b)
- **deps:** update module github.com/golangci/golangci-lint/v2 to v2.15.0 (#27) (5171c698)
- **deps:** update actions/setup-go action to v7.1.0 (01610e90)
- **deps:** update dependency golangci/golangci-lint to v2.15.0 (46cd643b)

## Version v0.12.0 (2026-11-23)

### Features

- add release-hook to update files in the release commit (f77d1f26)

### Fixes

- fail on shallow checkouts (c7c525c9)

### Ops and CI/CD

- harden ci config (f8948361)

### Chores and tidying

- **deps:** update actions/dependency-review-action action to v5.0.1 (3493a997)
- **deps:** update golangci/golangci-lint-action digest to ba0d7d2 (51af7d16)

## Version v0.11.0 (2026-10-14)

### Features

- add describe subcommand to keep versions consistent (3e502a8b)
- allow target-branch config to support hotfix releases properly (0b06d332)

## Version v0.10.0 (2026-10-09)

### Features

- deduct change-labels also for emergency changes (96519ffa)

### Chores and tidying

- **deps:** update golang deps to most recent versions (4bdc377b)

## Version v0.9.0 (2026-09-11)

### Features

- add support to deduct change labels from related commits (be1c7900)

### Fixes

- **ci:** avoid breaking coverage reports on PRs from forks (5eae83e2)

## Version v0.8.1 (2026-09-04)

### Fixes

- avoid failing on empty releases (c8d1c5b4)
- **ci:** use SEMANTICORE_TOKEN rather than GITHUB_TOKEN (e7e71ec0)

### Chores and tidying

- apply default linter config and fix related errors (cfb00c4c)
- **deps:** upgrade all depdencies and workflows to an up-to-date version (1214dcf1)

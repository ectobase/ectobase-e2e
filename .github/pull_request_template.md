<!--
The title is a Conventional Commit, such as "test: wait for the second host": a squash merge makes it
the subject of the commit on main. Sign off every commit with git commit -s.

A draft runs only the linters. Mark the pull request ready for review to run everything but the end-to-end
tests. The label e2e runs those too, for one to three hours.
-->

## What and why

## Checklist

- [ ] The change has its tests, the docs it affects and the generated files (make generated).
- [ ] It has the label e2e, or cannot change what the end-to-end tests do.

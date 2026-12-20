# `review doctor` keeps going when one subscription group cannot be read

`asc review doctor` reads the subscriptions of every subscription group of the
app. When App Store Connect answered 404 for one group's subscriptions, the
whole command failed with the not-found exit code (`4`) and reported nothing
about the rest of the app.

It now skips that group, checks everything else, and lists the skipped group
under `coverageWarnings` with the ID `review.coverage.subscription_group` and
the status `NOT_CHECKED`. The command exits `0` unless another read fails.
Blocking findings are still reported in `blockingChecks` with exit `0`, as
before.

A script that treated exit `4` as "a subscription group is unreadable" should
read `coverageWarnings` instead. A group listed there was not checked: treat
its state as unknown, not as ready.

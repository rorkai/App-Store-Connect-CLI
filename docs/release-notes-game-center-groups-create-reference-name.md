# `asc game-center groups create` without `--reference-name` deprecated

`asc game-center groups create` run without `--reference-name` creates an
unnamed Game Center group. It now prints a warning on stderr:

```text
Warning: creating a Game Center group without --reference-name is deprecated; --reference-name will be required in a future release.
```

The group is still created, and the request, JSON stdout, and exit code are
unchanged. A future release will require `--reference-name` and exit with
usage code `2` before sending any request.

## Migration

Name the group when you create it:

```bash
asc game-center groups create --reference-name "Group 1"
```

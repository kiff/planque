# Unreleased changes, one file each

A pull request that changes something a person or an integrator meets says so
here, in one new file named for the change (`changes/search-by-use.md`), and
never in [CHANGELOG.md](../CHANGELOG.md): two pull requests then never touch
the same line.

- **The entry** is one bullet, written as the changelog's are.
- **Nothing to say** (a refactor, a routine doc fix): no file.
- **Gathering them** is done by hand, when there are many or before a release:
  `bash tools/changelog-fold.sh`, on a branch named `changelog/<date>`. It
  puts every entry at the top of Unreleased, newest first, and removes the files.

# Third-party licences

This project is MIT licensed (see [LICENSE](LICENSE)). It bundles the following
third-party component:

## shine 4.0.1 (MP3 encoder)

- Project: <https://github.com/toots/shine>
- Version: v4.0.1, commit `bc6e1899a170a0f6f37a61da19453e86aaa1ff73`
- Licence: GNU Library General Public License, version 2 or later
  (LGPL-2.0-or-later)
- Location in this repository: [third_party/shine](third_party/shine)
- Licence text: [third_party/shine/LICENSE](third_party/shine/LICENSE)
- Provenance and linking notes: [third_party/shine/NOTICE](third_party/shine/NOTICE)

The sources are vendored unmodified. `mp3enc` links against them statically, as
required for the standalone ARM64 binary shipped to the Move; the complete
sources and build scripts are included so the binary can be relinked.

'use strict';
// Every user-visible name of the language in one place, so a project rename is
// a one-file change here plus package.json / grammar scopes / README.
module.exports = {
  DISPLAY: 'QuillGo', // human-readable name (message prefix, output channels)
  LANG: 'qgo', // VS Code language id
  EXT: '.qgo', // source file extension
  CLI: 'qgo', // CLI binary (and cmd/<CLI> in the repo)
  TAG: 'qgo', // Go build tag marking .go files with ? syntax
  SECTION: 'qgo', // settings section and command/context-key prefix
};

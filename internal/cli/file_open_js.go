package cli

// oNonblock is 0 in the browser: there is no OS filesystem, and the
// playground's opener (Options.ReadFile) serves every file flag.
const oNonblock = 0

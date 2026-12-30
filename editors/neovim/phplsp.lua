-- Neovim 0.11+ native LSP config example for phplsp.
-- Put the compiled phplsp executable on PATH.
vim.lsp.config("phplsp", {
  cmd = { "phplsp", "--stdio" },
  filetypes = { "php" },
  root_markers = { "composer.json", ".git" },
  init_options = {
    -- Leave unset to auto-detect from composer.json
    -- phpVersion = "8.1",
    indexVendor = false,
  },
})

vim.lsp.enable("phplsp")

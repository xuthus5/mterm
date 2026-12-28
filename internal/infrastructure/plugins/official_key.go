package plugins

// OfficialPublisherKey is the Ed25519 public key for plugins published by
// mterm. The matching private key is kept outside the repository and supplied
// to release builds through MTERM_OFFICIAL_PLUGIN_PRIVATE_KEY.
const OfficialPublisherKey = "hYbGuhG8ncMcxj14SWo4rmCCS5WFGpNTPsIxMDfUWqU="

// OfficialMarketKey verifies the signed static market index. It is separate
// from the plugin package publisher key and from the application updater key.
const OfficialMarketKey = "fhjcFrTa9NP84ubstKxEoRrLee9anQJPb9Mq+K2lsk4="

// DefaultOfficialMarketURL is the signed static market index published with
// mterm releases. The official market key above verifies this index; package
// signatures are still verified independently with the pinned publisher key.
const DefaultOfficialMarketURL = "https://github.com/xuthus5/mterm/releases/latest/download/plugin-market-index.json"

export const ETHERSCAN_SEPOLIA_BASE = 'https://sepolia.etherscan.io'

// explorerName 返回当前网络对应的区块浏览器名称。
// explorerName returns the human-readable block explorer label for the active network.
export function explorerName(network?: string): string {
  const n = (network || '').toLowerCase()
  if (n.includes('solana-devnet')) return 'Solscan Devnet'
  if (n.includes('solana')) return 'Solscan'
  if (n.includes('tron-nile')) return 'Nile TronScan'
  if (n.includes('tron')) return 'TronScan'
  if (n.includes('mainnet')) return 'Etherscan'
  return 'Sepolia Etherscan'
}

// shortHash 将长地址或交易哈希截短展示。
// shortHash truncates long hashes or addresses for compact table cells.
export function shortHash(val: string, head = 8, tail = 6): string {
  if (!val || val.length <= head + tail + 3) return val
  return `${val.slice(0, head)}...${val.slice(-tail)}`
}

// txExplorerUrl 按当前网络返回对应的区块浏览器交易详情链接（兼容 EVM、TRON 与 Solana）。
// txExplorerUrl builds a network-aware transaction explorer URL for EVM, TRON, and Solana.
export function txExplorerUrl(hash: string, network?: string): string {
  const n = (network || '').toLowerCase()
  if (n.includes('solana-devnet')) return `https://solscan.io/tx/${hash}?cluster=devnet`
  if (n.includes('solana')) return `https://solscan.io/tx/${hash}`
  if (n.includes('tron-nile')) return `https://nile.tronscan.org/#/transaction/${hash}`
  if (n.includes('tron')) return `https://tronscan.org/#/transaction/${hash}`
  if (n.includes('mainnet')) return `https://etherscan.io/tx/${hash}`
  return `${ETHERSCAN_SEPOLIA_BASE}/tx/${hash}`
}

// addressExplorerUrl 按当前网络返回对应的区块浏览器地址详情链接。
// addressExplorerUrl builds a network-aware address explorer URL for EVM, TRON, and Solana.
export function addressExplorerUrl(addr: string, network?: string): string {
  const n = (network || '').toLowerCase()
  if (n.includes('solana-devnet')) return `https://solscan.io/account/${addr}?cluster=devnet`
  if (n.includes('solana')) return `https://solscan.io/account/${addr}`
  if (n.includes('tron-nile')) return `https://nile.tronscan.org/#/address/${addr}`
  if (n.includes('tron')) return `https://tronscan.org/#/address/${addr}`
  if (n.includes('mainnet')) return `https://etherscan.io/address/${addr}`
  return `${ETHERSCAN_SEPOLIA_BASE}/address/${addr}`
}

// blockExplorerUrl 按当前网络返回对应的区块浏览器区块详情链接。
// blockExplorerUrl builds a network-aware block explorer URL for EVM, TRON, and Solana.
export function blockExplorerUrl(height: number, network?: string): string {
  const n = (network || '').toLowerCase()
  if (n.includes('solana-devnet')) return `https://solscan.io/block/${height}?cluster=devnet`
  if (n.includes('solana')) return `https://solscan.io/block/${height}`
  if (n.includes('tron-nile')) return `https://nile.tronscan.org/#/block/${height}`
  if (n.includes('tron')) return `https://tronscan.org/#/block/${height}`
  if (n.includes('mainnet')) return `https://etherscan.io/block/${height}`
  return `${ETHERSCAN_SEPOLIA_BASE}/block/${height}`
}

// formatTokenAmount 使用 BigInt 精确按 decimals 格式化最小单位整数，避免 JS Number 丢失 uint256 精度。
// formatTokenAmount formats raw integer amounts with BigInt decimal scaling to preserve uint256 precision.
export function formatTokenAmount(amountRaw: string, decimals?: number, symbol?: string): string {
  if (!amountRaw) return '0'
  if (!decimals || decimals <= 0) {
    return symbol ? `${amountRaw} ${symbol}` : amountRaw
  }
  try {
    const val = BigInt(amountRaw)
    const negative = val < 0n
    const abs = negative ? -val : val
    const base = 10n ** BigInt(decimals)
    const integer = abs / base
    const fractionRaw = (abs % base).toString().padStart(decimals, '0')
    // 最多保留 6 位小数去尾零，完整精度仍可通过 tooltip / 详情抽屉查看 amountRaw。
    // Trim trailing zeros and cap display to 6 fractional digits while amountRaw stays exact.
    const fraction = fractionRaw.slice(0, 6).replace(/0+$/, '')
    const formatted = `${negative ? '-' : ''}${integer.toString()}${fraction ? `.${fraction}` : ''}`
    return symbol ? `${formatted} ${symbol}` : formatted
  } catch {
    return symbol ? `${amountRaw} ${symbol}` : amountRaw
  }
}

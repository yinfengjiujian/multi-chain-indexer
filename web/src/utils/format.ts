export const ETHERSCAN_SEPOLIA_BASE = 'https://sepolia.etherscan.io'

// shortHash 将长地址或交易哈希截短展示。
// shortHash truncates long hashes or addresses for compact table cells.
export function shortHash(val: string, head = 8, tail = 6): string {
  if (!val || val.length <= head + tail + 3) return val
  return `${val.slice(0, head)}...${val.slice(-tail)}`
}

// txExplorerUrl 返回 Sepolia Etherscan 交易详情链接。
// txExplorerUrl builds a Sepolia Etherscan transaction link.
export function txExplorerUrl(hash: string): string {
  return `${ETHERSCAN_SEPOLIA_BASE}/tx/${hash}`
}

// addressExplorerUrl 返回 Sepolia Etherscan 地址详情链接。
// addressExplorerUrl builds a Sepolia Etherscan address link.
export function addressExplorerUrl(addr: string): string {
  return `${ETHERSCAN_SEPOLIA_BASE}/address/${addr}`
}

// blockExplorerUrl 返回 Sepolia Etherscan 区块详情链接。
// blockExplorerUrl builds a Sepolia Etherscan block link.
export function blockExplorerUrl(height: number): string {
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

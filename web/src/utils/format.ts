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

import { createWalletClient, custom, parseEther, type Address, type EIP1193Provider } from 'viem'
import { sepolia } from 'viem/chains'

declare global {
  interface Window {
    ethereum?: EIP1193Provider
  }
}

// hasInjectedWallet 判断浏览器是否安装了 MetaMask 等 EIP-1193 钱包扩展。
// hasInjectedWallet reports whether an injected EIP-1193 wallet is available.
export function hasInjectedWallet(): boolean {
  return typeof window !== 'undefined' && Boolean(window.ethereum)
}

// connectSepoliaWallet 连接钱包并请求切换到 Ethereum Sepolia 测试网。
// connectSepoliaWallet connects the browser wallet and requests switching to Sepolia.
export async function connectSepoliaWallet(): Promise<Address> {
  if (!window.ethereum) {
    throw new Error('未检测到 MetaMask 或其他浏览器钱包扩展')
  }
  const client = createWalletClient({
    chain: sepolia,
    transport: custom(window.ethereum),
  })
  const [account] = await client.requestAddresses()
  if (!account) {
    throw new Error('未获取到钱包地址')
  }
  try {
    await client.switchChain({ id: sepolia.id })
  } catch {
    // 钱包未添加 Sepolia 时允许用户在钱包弹窗中手动确认切换。
    // Ignore auto-switch failure so users can switch manually inside the wallet.
  }
  return account
}

// sendSepoliaTestTx 使用 viem 发起一笔 Sepolia 测试网 ETH 转账。
// sendSepoliaTestTx broadcasts a small Sepolia ETH transfer using viem.
export async function sendSepoliaTestTx(
  from: Address,
  to: Address,
  ethAmount: string,
): Promise<`0x${string}`> {
  if (!window.ethereum) {
    throw new Error('未检测到浏览器钱包扩展')
  }
  const client = createWalletClient({
    account: from,
    chain: sepolia,
    transport: custom(window.ethereum),
  })
  return client.sendTransaction({
    account: from,
    to,
    value: parseEther(ethAmount),
    chain: sepolia,
  })
}

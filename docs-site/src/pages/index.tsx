import type {ReactNode} from 'react';
import Link from '@docusaurus/Link';
import useDocusaurusContext from '@docusaurus/useDocusaurusContext';
import Layout from '@theme/Layout';
import styles from './index.module.css';
import HomepageFeatures from '../components/HomepageFeatures';

export default function Home(): ReactNode {
  const {siteConfig} = useDocusaurusContext();
  return (
    <Layout title={siteConfig.title} description="按组检测代理节点的存活、速度与流媒体解锁，并导出 Mihomo、sing-box 等格式的订阅文件。">
      {/* 使用 homeWrapper 包装，实现垂直居中布局 */}
      <div className={styles.homeWrapper}>
        <main className={styles.mainContent}>
          <div className={styles.heroContainer}>
            <h1 className={styles.title}>{siteConfig.title}</h1>
            <p className={styles.subtitle}>
              检测订阅节点，按组生成 Mihomo、sing-box、Surge、Loon、Quantumult X、Stash、Egern 格式的订阅文件。
            </p>

            <div className={styles.actions}>
              <Link className={styles.primaryBtn} to="/docs/Home">
                使用说明
              </Link>
            </div>
          </div>

          <HomepageFeatures/>
        </main>
      </div>
    </Layout>
  );
}

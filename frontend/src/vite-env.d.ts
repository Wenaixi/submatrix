/// <reference types="vite/client" />

// 这行引用的作用：Vite 项目里 `import './styles/index.css'` 这类副作用导入
// 不是普通 ES 模块，TS 默认找不到它的类型声明，会报 TS2882。
// Vite 官方在模板里用 `vite/client` 这一份类型声明覆盖 CSS / 图片 / ?raw 等
// 特殊导入形态。缺了它，任何 CSS 导入都会让 `tsc --noEmit` 失败。

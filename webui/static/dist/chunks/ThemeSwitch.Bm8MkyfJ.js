import{r as i,j as h,T as d}from"./theme.DOLAgJA0.js";/**
 * @license lucide-react v0.468.0 - ISC
 *
 * This source code is licensed under the ISC license.
 * See the LICENSE file in the root directory of this source tree.
 */const w=r=>r.replace(/([a-z0-9])([A-Z])/g,"$1-$2").toLowerCase(),u=(...r)=>r.filter((t,o,a)=>!!t&&t.trim()!==""&&a.indexOf(t)===o).join(" ").trim();/**
 * @license lucide-react v0.468.0 - ISC
 *
 * This source code is licensed under the ISC license.
 * See the LICENSE file in the root directory of this source tree.
 */var x={xmlns:"http://www.w3.org/2000/svg",width:24,height:24,viewBox:"0 0 24 24",fill:"none",stroke:"currentColor",strokeWidth:2,strokeLinecap:"round",strokeLinejoin:"round"};/**
 * @license lucide-react v0.468.0 - ISC
 *
 * This source code is licensed under the ISC license.
 * See the LICENSE file in the root directory of this source tree.
 */const f=i.forwardRef(({color:r="currentColor",size:t=24,strokeWidth:o=2,absoluteStrokeWidth:a,className:e="",children:n,iconNode:c,...m},k)=>i.createElement("svg",{ref:k,...x,width:t,height:t,stroke:r,strokeWidth:a?Number(o)*24/Number(t):o,className:u("lucide",e),...m},[...c.map(([y,p])=>i.createElement(y,p)),...Array.isArray(n)?n:[n]]));/**
 * @license lucide-react v0.468.0 - ISC
 *
 * This source code is licensed under the ISC license.
 * See the LICENSE file in the root directory of this source tree.
 */const l=(r,t)=>{const o=i.forwardRef(({className:a,...e},n)=>i.createElement(f,{ref:n,iconNode:t,className:u(`lucide-${w(r)}`,a),...e}));return o.displayName=`${r}`,o};/**
 * @license lucide-react v0.468.0 - ISC
 *
 * This source code is licensed under the ISC license.
 * See the LICENSE file in the root directory of this source tree.
 */const g=l("Monitor",[["rect",{width:"20",height:"14",x:"2",y:"3",rx:"2",key:"48i651"}],["line",{x1:"8",x2:"16",y1:"21",y2:"21",key:"1svkeh"}],["line",{x1:"12",x2:"12",y1:"17",y2:"21",key:"vw1qmm"}]]);/**
 * @license lucide-react v0.468.0 - ISC
 *
 * This source code is licensed under the ISC license.
 * See the LICENSE file in the root directory of this source tree.
 */const v=l("Moon",[["path",{d:"M12 3a6 6 0 0 0 9 9 9 9 0 1 1-9-9Z",key:"a7tn18"}]]);/**
 * @license lucide-react v0.468.0 - ISC
 *
 * This source code is licensed under the ISC license.
 * See the LICENSE file in the root directory of this source tree.
 */const b=l("Sun",[["circle",{cx:"12",cy:"12",r:"4",key:"4exip2"}],["path",{d:"M12 2v2",key:"tus03m"}],["path",{d:"M12 20v2",key:"1lh1kg"}],["path",{d:"m4.93 4.93 1.41 1.41",key:"149t6j"}],["path",{d:"m17.66 17.66 1.41 1.41",key:"ptbguv"}],["path",{d:"M2 12h2",key:"1t8f8n"}],["path",{d:"M20 12h2",key:"1q8mjw"}],["path",{d:"m6.34 17.66-1.41 1.41",key:"1m8zz5"}],["path",{d:"m19.07 4.93-1.41 1.41",key:"1shlcs"}]]),s=["light","auto","dark"],j={light:b,auto:g,dark:v};function A({value:r,onChange:t,compact:o=!1}){function a(e){const n=s.indexOf(r);e.key==="ArrowRight"||e.key==="ArrowDown"?(e.preventDefault(),t(s[(n+1)%s.length])):(e.key==="ArrowLeft"||e.key==="ArrowUp")&&(e.preventDefault(),t(s[(n-1+s.length)%s.length]))}return h.jsx("div",{className:`theme-switch${o?" is-compact":""}`,role:"radiogroup","aria-label":"主题",tabIndex:0,onKeyDown:a,children:s.map(e=>{const n=j[e],c=r===e;return h.jsxs("button",{type:"button",role:"radio","aria-checked":c,title:d[e],className:`theme-switch-item${c?" is-active":""}`,onClick:()=>t(e),children:[h.jsx(n,{size:o?14:15,"aria-hidden":"true"}),!o&&h.jsx("span",{children:d[e]})]},e)})})}export{A as T,l as c};

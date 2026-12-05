import { Suspense } from "react";

import { NodeAccessView } from "./node-access-view";

/** NodeAccessPage sets each platform node's access mode. The view reads the
 * ?node= preselection, so it sits behind a Suspense boundary.
 * NodeAccessPage 设置每台平台节点的访问方式。视图读取 ?node= 预选参数，因此放在
 * Suspense 边界内。 */
export default function NodeAccessPage() {
  return <Suspense fallback={null}><NodeAccessView /></Suspense>;
}

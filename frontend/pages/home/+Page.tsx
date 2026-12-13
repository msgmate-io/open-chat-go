import React from "react";

import AppEntry from "@/components/sections/AppEntry";

// The stable app entry.
//
// "/" is the app entry by default, but a deployment can serve the product
// landing there instead (OCI_PRODUCT_LANDING_PAGES_SERVE_AT_ROOT). Every
// landing page then links "Open app" here, so the normal entry always has a
// stable URL that is never taken by the landing.
export default function Page() {
  return <AppEntry />
}

import React from "react";

import AppEntry from "@/components/sections/AppEntry";

// The site root: the normal app entry.
//
// A deployment may opt into the *product landing* being the document served
// here (the product_landing_pages integration's
// `OCI_PRODUCT_LANDING_PAGES_SERVE_AT_ROOT`, default false). That decision is
// made on the server, which returns the active landing's prerendered markup for
// "/" for anonymous visitors - so nothing in this page redirects, navigates
// away or fetches landing metadata on the client. A signed-in visitor, or a
// deployment without the toggle, gets the app entry rendered here.
//
// The same component is mounted at /home, the stable app entry every landing
// page links to.
export default function Page() {
  return <AppEntry />
}

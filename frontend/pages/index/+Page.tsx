import React from "react";
import { navigate } from 'vike/client/router'
import { LandingHero } from "@/components/sections/LandingPage"
import { useTabs } from "@/components/sections/LandingPage";
import { LandingMarketingSections } from "@/components/marketing/LandingSections";
import { useAccountManagementGate } from "@/lib/accountManagement";
import { useEffect } from "react";

export default function Page() {
  const setTab = useTabs(state => state.setTab);
  // ci#1314: the closing call to action has to offer the same primary action the
  // hero offers. The gate is a client-side fetch, so the prerendered HTML keeps
  // the neutral "log in" link and hydration upgrades it once the gate resolves.
  const accountManagement = useAccountManagementGate()

  useEffect(() => {
    setTab("index");
  }, [setTab]);

  // ci#1314: the marketing header/footer link the product overview as
  // `/#landing-value-props`. The tail is prerendered, but a cross-page deep link
  // scrolls before hydration settles, so re-apply the fragment once the tail is
  // mounted. Only `landing-*` fragments are handled here; anything else belongs
  // to the route it was requested on.
  useEffect(() => {
    if (typeof window === "undefined") return;
    const fragment = window.location.hash.replace("#", "");
    if (!fragment.startsWith("landing-")) return;
    document.getElementById(fragment)?.scrollIntoView({ block: "start" });
  }, []);

  return <>
    <LandingHero navigateTo={(to: string) => {navigate(to)}} />
    {/* Long-form marketing tail below the cinematic hero (ci#1314). It lives in
        the scrollable `.oc-app-content` wrapper, and the native mobile shell
        hides it via `html[data-openchat-runtime="mobile"]` in layouts/style.css. */}
    <div className="landing-marketing-tail">
      <LandingMarketingSections
        navigateTo={(to: string) => {navigate(to)}}
        signupAvailable={accountManagement.signupAvailable}
      />
    </div>
  </>
}

import React from "react";
import { navigate } from 'vike/client/router'
import { LandingHero } from "@/components/sections/LandingPage"
import { useTabs } from "@/components/sections/LandingPage";
import { useEffect } from "react";
import { useCurrentUser } from "@open-chat-go/ui";

// Direct host visits can be routed to the active landing entry page when the
// deployment opts in (the product_landing_pages integration declares
// `root_redirect`, default false; msgmate.io enables it). The rule is
// deliberately narrow:
//
//   * only a *hard* navigation to this URL is considered - a client-side
//     navigation to "/" (e.g. clicking the logo) always renders the app entry.
//     A browser reload is a hard navigation too: operators testing the toggle
//     reload "/" instead of typing the URL again, and excluding `reload` made
//     an enabled redirect look broken,
//   * only anonymous visitors are redirected - a signed-in user keeps the
//     normal entry, and the login route itself is untouched,
//   * the landing the visitor lands on is whatever variant is active, so the
//     redirect never pins a specific page.
//
// If the metadata read fails, nothing happens: the app entry is the safe
// default.
const isHardNavigation = (): boolean => {
  if (typeof window === "undefined" || typeof performance === "undefined") {
    return false;
  }
  try {
    const [entry] = performance.getEntriesByType("navigation") as PerformanceNavigationTiming[];
    return entry?.type === "navigate" || entry?.type === "reload";
  } catch {
    return false;
  }
};

export default function Page() {
  const setTab = useTabs(state => state.setTab);
  const { data: user, isLoading } = useCurrentUser();

  useEffect(() => {
    setTab("index");
  }, [setTab]);

  useEffect(() => {
    if (isLoading || user) return;
    if (!isHardNavigation()) return;
    let cancelled = false;
    const landingEntry = async () => {
      try {
        const response = await fetch("/public/landing-variant", {
          headers: { Accept: "application/json" },
        });
        if (!response.ok) return;
        const data = (await response.json()) as { redirect_root?: boolean };
        if (!cancelled && data.redirect_root) {
          navigate("/overview");
        }
      } catch {
        // Keep the app entry: a failed metadata read must never block "/".
      }
    };
    void landingEntry();
    return () => {
      cancelled = true;
    };
  }, [isLoading, user]);

  return  <LandingHero navigateTo={(to: string) => {navigate(to)}} />
}

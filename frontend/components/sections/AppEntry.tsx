"use client"

import React, { useEffect } from "react"
import { navigate } from "vike/client/router"

import { LandingHero, useTabs } from "@/components/sections/LandingPage"

// The normal app entry: the LandingPage shell with its login / sign-up tabs.
//
// It is rendered at two routes on purpose:
//
//   * "/" - the root stays the app entry by default, and also for a signed-in
//     visitor when a deployment serves the landing at the root
//     (`OCI_PRODUCT_LANDING_PAGES_SERVE_AT_ROOT`, resolved by the Go server),
//   * "/home" - a stable path for the app entry. Without it, a deployment that
//     serves the landing at "/" would leave no linkable app entry for the
//     landing pages (they link here).
//
// Both routes render exactly the same component, so there is one app entry.
export default function AppEntry() {
    const setTab = useTabs(state => state.setTab)

    useEffect(() => {
        setTab("index")
    }, [setTab])

    return <LandingHero navigateTo={(to: string) => { navigate(to) }} />
}

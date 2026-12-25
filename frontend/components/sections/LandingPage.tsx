"use client"

import React, { useEffect, useState } from "react";

import { BookOpen, Sparkles } from "lucide-react"
import { CinematicLogo } from "@/components/CinematicLogo"
import { ConnectedThemeSelector } from "@open-chat-go/ui"
import {
  Button,
  Dialog,
  DialogContent,
  DialogDescription,
  DialogTitle,
  Text,
  TextTypes,
  Typewriter,
  clampCssSize,
  clampCssSizeVh,
  openChatLandingTypewriterTexts,
  AUTH_SHELL_CLASSES,
  AUTH_BODY_CLASSES,
  AUTH_PANEL_CLASSES,
  AUTH_CONTENT_CLASSES,
  AUTH_THEME_TOGGLE_CLASSES,
  IntegrationFrontendAttribution,
  formatIntegrationVersionLine,
  useIntegrationFrontendConfig,
} from "@open-chat-go/ui"
import { create } from 'zustand'
import { devtools } from 'zustand/middleware'
import { LoginSection } from "@/components/sections/LoginSection"
import RegisterSection from "@/components/sections/RegisterSection"
import EmailVerificationSection from "@/components/sections/EmailVerificationSection"
import SignupRequestSentSection from "@/components/sections/SignupRequestSentSection"
import { Cookies } from "typescript-cookie";
import useSWR from "swr";
import { fetcher } from "@/lib/utils";
import { MobileServerSelector } from "@/components/mobile/MobileServerSelector";
import { isMobileAppRuntime } from "@open-chat-go/ui";
import {
    SIGNUP_UNAVAILABLE_INTEGRATION_ABSENT_MESSAGE,
    isDeviceLoginEnabled,
    isDeviceLoginVisibleByDefault,
    landingTabForPathname,
    useAccountManagementGate,
    type AccountManagementPublicConfig,
} from "@/lib/accountManagement";


interface TabState {
    tab: string
    setTab: (tab: string) => void
}

export const useTabs = create<TabState>()(
      devtools(
          (set) => ({
            tab: "index",
            setTab: (tab) => {
              set({ tab })
            },
          }),
        )
    )

const TEXTS = openChatLandingTypewriterTexts

// Wraps the cinematic logo in a viewport-clamped square so the landing/login
// hero art never overflows a very short / near-square device (the native app
// screenshots). The logo itself fills the wrapper (`fluid`). On the mobile hero
// the `vhRatio` bound additionally shrinks the logo on short viewports so the
// Open-Chat button and the native server selector stay above the fixed action
// bar.
function ResponsiveLogo({
    preferredPx,
    vminRatio,
    vhRatio,
    className,
    logoUrl,
}: {
    preferredPx: number
    vminRatio: number
    vhRatio?: number
    className?: string
    logoUrl?: string
}) {
    const size = vhRatio === undefined
        ? clampCssSize(preferredPx, vminRatio)
        : clampCssSizeVh(preferredPx, vminRatio, vhRatio)
    return (
        <div className={className} style={{ width: size, height: size }}>
            <CinematicLogo fluid className="pointer-events-none" logoUrl={logoUrl} />
        </div>
    )
}

function GenerateTextForLoggedInUser(user: { name?: string }) {
    return [{
        model: "cognitivecomputations/dolphin-2.6-mixtral-8x7b",
        prompt: "Starting a new conversation",
        completion: `Welcome back ${user?.name}! Ready to explore some advanced AI capabilities together?`
    }, {
        model: "gpt-4o",
        prompt: "Greeting the user",
        completion: `Great to see you again ${user?.name}! What would you like to work on today?`
    }, {
        model: "meta-llama/Meta-Llama-3-8B-Instruct",
        prompt: "User returns to chat",
        completion: `${user?.name} has returned! Let's make something amazing happen.`
    }, {
        model: "databricks/dbrx-instruct",
        prompt: "Welcoming user back",
        completion: `Welcome back to Open Chat, ${user?.name}! Whether you want to chat, create, or analyze - I'm here to help.`
    }, {
        model: "llama3-70b-8192",
        prompt: "Personal greeting",
        completion: `Hello ${user?.name}! Looking forward to another productive conversation. What's on your mind?`
    }]
}

const footerLinkClass =
  "h-auto px-2 py-1 text-sm font-normal text-muted-foreground shadow-none hover:bg-muted hover:text-foreground";
const SHOW_LANDING_FOOTER_LINKS = false

// Landing release-announcement video (played by the floating
// "Watch Release Announcement" button).
const LANDING_DEMO_VIDEO_URL = "https://youtu.be/k4_KK-o8jEU"

function toYouTubeEmbedUrl(url: string): string {
    if (!url) return ""
    try {
        const parsed = new URL(url)
        const id = parsed.hostname.includes("youtu.be")
            ? parsed.pathname.slice(1)
            : parsed.searchParams.get("v") ?? parsed.pathname.split("/").pop() ?? ""
        return id ? `https://www.youtube.com/embed/${id}?autoplay=1&playsinline=1&rel=0` : ""
    } catch {
        return ""
    }
}

function DefaultFooter({ navigateTo }: { navigateTo: (to: string) => void }) {
    if (!SHOW_LANDING_FOOTER_LINKS) {
        return null
    }

    return (
        <div className="flex flex-row flex-wrap items-center justify-center gap-x-1 gap-y-1 w-full p-2">
            <Button
                variant="ghost"
                className={footerLinkClass}
                onClick={() => navigateTo("/docs")}
            >
                Documentation
            </Button>
            <span className="text-muted-foreground/40 select-none" aria-hidden="true">|</span>
            <Button
                variant="ghost"
                className={footerLinkClass}
                asChild
            >
                <a
                    href="https://git.msgmate.io/open-chat/open-chat-go"
                    target="_blank"
                    rel="noopener noreferrer"
                >
                    Repository
                </a>
            </Button>
            <span className="text-muted-foreground/40 select-none" aria-hidden="true">|</span>
            <Button
                variant="ghost"
                className={footerLinkClass}
                asChild
            >
                <a
                    href="https://msgmate-io.github.io/open-chat-go/"
                    target="_blank"
                    rel="noopener noreferrer"
                >
                    Design System
                </a>
            </Button>
        </div>
    )
}

function IndexTab({
    hasSignupEnabled,
    navigateTo,
    brandName,
    logoUrl,
}: {
    hasSignupEnabled: boolean,
    navigateTo: (to: string) => void,
    brandName: string,
    logoUrl?: string,
}) {
    const setTab = useTabs(state => state.setTab)
    const { data: user, isLoading, error } = useSWR(`/api/v1/user/self`, fetcher)
    const [isLoggedIn, setIsLoggedIn] = useState(false)
    const [isMobileRuntime, setIsMobileRuntime] = useState(false)

    useEffect(() => {
        setIsLoggedIn(
            Cookies.get("oc_client_state") === "true" && !isLoading && !error && !!user,
        )
    }, [isLoading, error, user])

    useEffect(() => {
        setIsMobileRuntime(isMobileAppRuntime())
    }, [])

    const pillClass = "rounded-full md:py-6 md:text-xl text-md py-4 font-bold w-full max-w-[240px] bg-transparent text-secondary-foreground hover:bg-accent hover:text-accent-foreground"

    return <div className="flex w-full flex-col items-center justify-center">
        {isLoggedIn ? (
            <>
                <div className="mb-4 md:hidden [@media(max-height:700px)]:mb-2">
                    <div className="flex flex-col items-center gap-3 rounded-3xl bg-secondary/70 p-5 [@media(max-height:700px)]:gap-2 [@media(max-height:700px)]:p-3">
                        <ResponsiveLogo preferredPx={330} vminRatio={0.5} vhRatio={0.28} className="pointer-events-none" logoUrl={logoUrl} />
                        <Button variant="ghost" className={pillClass} onClick={() => navigateTo("/chat")}>{brandName}</Button>
                        {isMobileRuntime ? (
                            <div className="w-full max-w-[260px]">
                                <MobileServerSelector className="w-full" />
                            </div>
                        ) : null}
                    </div>
                </div>
                <div className="mb-6 hidden md:block">
                    <div className="flex flex-col items-center gap-4 rounded-3xl bg-secondary/70 p-6">
                        <ResponsiveLogo preferredPx={480} vminRatio={0.6} className="pointer-events-none" logoUrl={logoUrl} />
                        <Button variant="ghost" className={pillClass} onClick={() => navigateTo("/chat")}>{brandName}</Button>
                        {isMobileRuntime ? (
                            <div className="w-full max-w-[260px]">
                                <MobileServerSelector className="w-full" />
                            </div>
                        ) : null}
                    </div>
                </div>
            </>
        ) : (
            <>
                <div className="mb-4 md:hidden [@media(max-height:700px)]:mb-2" style={{ perspective: "1400px" }}>
                    <div
                        className="group relative"
                        style={{ width: clampCssSizeVh(330, 0.5, 0.28), height: clampCssSizeVh(330, 0.5, 0.28) }}
                        tabIndex={0}
                    >
                        <div className="relative h-full w-full transition-transform duration-700 [transform-style:preserve-3d] group-hover:[transform:rotateY(180deg)] group-focus:[transform:rotateY(180deg)] group-focus-within:[transform:rotateY(180deg)]">
                            <div className="absolute inset-0 flex items-center justify-center [backface-visibility:hidden]">
                                <CinematicLogo fluid className={"pointer-events-none"} logoUrl={logoUrl} />
                            </div>
                            <div className="absolute inset-0 flex flex-col items-center justify-center gap-3 rounded-3xl bg-secondary/70 p-5 [backface-visibility:hidden] [transform:rotateY(180deg)] [@media(max-height:700px)]:gap-2 [@media(max-height:700px)]:p-3">
                                {hasSignupEnabled && <Button variant="ghost" className={pillClass} onClick={() => {
                                    navigateTo("/sign-up")
                                }}>Sign-up</Button>}
                                <Button variant="ghost" className={pillClass} onClick={() => {
                                    const isAuthorized = Cookies.get("oc_client_state")
                                    if (isAuthorized === "true") {
                                        navigateTo("/chat")
                                    } else {
                                        navigateTo("/login")
                                    }
                                }}>{(isLoading || error) ? "Log-In" : "Go-To-Chat"}</Button>
                            </div>
                        </div>
                    </div>
                </div>
                <div className="mb-6 hidden md:block" style={{ perspective: "1700px" }}>
                    <div
                        className="group relative"
                        style={{ width: clampCssSize(480, 0.6), height: clampCssSize(480, 0.6) }}
                        tabIndex={0}
                    >
                        <div className="relative h-full w-full transition-transform duration-700 [transform-style:preserve-3d] group-hover:[transform:rotateY(180deg)] group-focus:[transform:rotateY(180deg)] group-focus-within:[transform:rotateY(180deg)]">
                            <div className="absolute inset-0 flex items-center justify-center [backface-visibility:hidden]">
                                <CinematicLogo fluid className={"pointer-events-none"} logoUrl={logoUrl} />
                            </div>
                            <div className="absolute inset-0 flex flex-col items-center justify-center gap-4 rounded-3xl bg-secondary/70 p-6 [backface-visibility:hidden] [transform:rotateY(180deg)]">
                                {hasSignupEnabled && <Button variant="ghost" className={pillClass} onClick={() => {
                                    navigateTo("/sign-up")
                                }}>Sign-up</Button>}
                                <Button variant="ghost" className={pillClass} onClick={() => {
                                    const isAuthorized = Cookies.get("oc_client_state")
                                    if (isAuthorized === "true") {
                                        navigateTo("/chat")
                                    } else {
                                        navigateTo("/login")
                                    }
                                }}>{(isLoading || error) ? "Log-In" : "Go-To-Chat"}</Button>
                            </div>
                        </div>
                    </div>
                </div>
            </>
        )}
    </div>
}

function RegisterTab({
    signupAvailable,
    integrationPresent,
    config,
    navigateTo,
}: {
    signupAvailable: boolean,
    integrationPresent: boolean,
    config?: AccountManagementPublicConfig,
    navigateTo: (to: string) => void,
}){
    if (signupAvailable) {
        return <RegisterSection
            navigateTo={navigateTo}
            signupRequiresAdminApproval={Boolean(config?.signup_requires_admin_approval)}
            googleSignupEnabled={Boolean(config?.google_signup_enabled)}
            googleClientID={config?.google_client_id}
            googleSignupRedirectURL={config?.google_signup_redirect_url}
        />
    }

    // ci#1150: two distinct states. When the account_management integration is
    // not deployed on this server there is no closed beta to talk about - the
    // server simply has no account creation. Only the present-but-disabled case
    // keeps the closed beta / early access wording.
    return <div data-testid="landing-register-unavailable">
        <div className="flex flex-col items-center content-center justify-center pb-2 text-secondary-foreground">
            <Text type={TextTypes.Heading5} tag="h1" bold center>
                {integrationPresent ? "No Sign-up Yet!" : "Sign-up unavailable"}
            </Text>
            <Text type={TextTypes.Body4} center className="mt-2">
                {integrationPresent ? (
                    <>
                        We are in closed beta, you can contact{" "}
                        <a href="mailto:tim@msgmate.io" className="text-primary font-bold hover:underline">
                            tim@msgmate.io
                        </a>{" "}
                        to get early access.
                    </>
                ) : SIGNUP_UNAVAILABLE_INTEGRATION_ABSENT_MESSAGE}
            </Text>
        </div>
    </div>
}

function SignupRequestTab({
    navigateTo,
}: {
    navigateTo: (to: string) => void,
}) {
    const params = typeof window !== "undefined" ? new URLSearchParams(window.location.search) : null
    const email = params?.get("email") || undefined
    return <SignupRequestSentSection navigateTo={navigateTo} email={email} />
}

export function LandingHero({
    navigateTo
}: {
    navigateTo: (to: string) => void
}) {
    const tab = useTabs(state => state.tab)
    const setTab = useTabs(state => state.setTab)
    const { data: user, isLoading, error } = useSWR(`/api/v1/user/self`, fetcher)
    // ci#1150: account creation is a full-only, integration-provided page. The
    // gate collapses "config 404 / error" (integration absent) and
    // "signup_enabled !== true" (present but disabled) into "no sign-up here".
    const accountManagement = useAccountManagementGate()
    const accountManagementConfig = accountManagement.config
    const signupAvailable = accountManagement.signupAvailable
    const integrationPresent = accountManagement.integrationPresent
    const signupGateResolved = accountManagement.status !== "loading"
    const { data: versionData } = useSWR(`/api/version`, fetcher)
    // Generic integration frontend-extension chrome. A build/profile without a
    // contributing extension resolves to the empty config and every value below
    // falls back to the stock copy, logo and animation.
    const frontendChrome = useIntegrationFrontendConfig()
    const brandName = "Open-Chat"
    const logoUrl = frontendChrome.logoUrl
    // Corner quick link ("What can <brand> do?"). A contributing extension may
    // hide it outright or repoint/relabel it; absent values keep the stock
    // /overview button.
    const homeLinkHidden = frontendChrome.homeLink?.hidden === true
    const homeLinkURL = frontendChrome.homeLink?.url
    const homeLinkLabel = frontendChrome.homeLink?.label
    const [isVideoOpen, setIsVideoOpen] = useState(false)
    const demoEmbedUrl = toYouTubeEmbedUrl(LANDING_DEMO_VIDEO_URL)

    // `/sign-up` is served by the tracked landing shell when no integration
    // contributes that page, so the tab has to be derived from the pathname.
    // An explicit deep link into the register tab has to survive the gate
    // effect below: on a server without account creation that tab is exactly
    // where the "Account creation is not available on this server." placeholder
    // is rendered, so bouncing it back to `index` would hide the explanation
    // the user was deep-linked to.
    const pathnameRequestsRegisterTab = landingTabForPathname(
        typeof window !== "undefined" ? window.location.pathname : null,
    ) === "register"
    useEffect(() => {
        if (pathnameRequestsRegisterTab) {
            setTab("register")
        }
    }, [pathnameRequestsRegisterTab, setTab])

    useEffect(() => {
        if (!signupGateResolved) {
            return
        }
        // A `/sign-up` deep link stays on the register tab even when the gate
        // says there is no sign-up: that is where the placeholder lives.
        if (!signupAvailable && tab === "register" && !pathnameRequestsRegisterTab) {
            setTab("index")
        }
        if ((!signupAvailable || !Boolean(accountManagementConfig?.signup_requires_admin_approval)) && tab === "signup-request-send") {
            setTab("index")
        }
    }, [accountManagementConfig?.signup_requires_admin_approval, pathnameRequestsRegisterTab, signupAvailable, setTab, signupGateResolved, tab])

    return <>
        <div className={AUTH_SHELL_CLASSES}>
            <div className="relative z-40 w-full md:absolute md:left-0 md:top-0 md:w-2/3">
                <div className="flex w-full flex-col items-start p-4 text-foreground md:flex-row md:bg-background/80 md:backdrop-blur">
                    <Text type={TextTypes.Heading5} tag="div" bold>
                        {brandName}
                    </Text>
                    <Text type={TextTypes.Body6} color="muted" className="mt-1 ml-0 md:mt-3 md:ml-1">
                        {frontendChrome.versionLine
                            ? formatIntegrationVersionLine(frontendChrome.versionLine, versionData?.version)
                            : <>and Service Msgmate.io by TBS (beta-{versionData?.version || 'loading...'})</>}
                    </Text>
                </div>
            </div>
            <div className={AUTH_BODY_CLASSES}>
                <div className="hidden md:flex flex-col flex-grow items-center justify-center content-center bg-background md:w-2/3 h-full shadow-xl z-10 relative text-foreground">
                    <Typewriter
                        fullHeight
                        typingSpeed={10}
                        persistKey="landing-typewriter"
                        texts={frontendChrome.typewriter ?? ((isLoading || error) ? TEXTS : GenerateTextForLoggedInUser(user))}
                    />
                </div>
                <div className={AUTH_PANEL_CLASSES}>
                    <div className={AUTH_THEME_TOGGLE_CLASSES} data-testid="landing-theme-toggle">
                        <div className="p-2 hover:bg-accent rounded-xl z-40">
                            <ConnectedThemeSelector variant="icon-dropdown" />
                        </div>
                    </div>
                    <div className={AUTH_CONTENT_CLASSES}>
                        {tab === "index" && <IndexTab hasSignupEnabled={signupAvailable} navigateTo={navigateTo} brandName={brandName} logoUrl={logoUrl}/>} 
                        {tab === "login" && <LoginSection
                            navigateTo={navigateTo}
                            onSignUpClick={() => navigateTo("/sign-up")}
                            signupAvailable={signupAvailable}
                            googleLoginEnabled={Boolean(accountManagementConfig?.google_signup_enabled)}
                            googleLoginVisibleByDefault={
                                accountManagementConfig?.google_login_visible_by_default === true
                            }
                            deviceLoginEnabled={isDeviceLoginEnabled(accountManagementConfig)}
                            deviceLoginVisibleByDefault={
                                isDeviceLoginVisibleByDefault(accountManagementConfig)
                            }
                            googleClientID={accountManagementConfig?.google_client_id}
                            googleLoginRedirectURL={accountManagementConfig?.google_signup_redirect_url}
                            deviceLoginEnabled={accountManagementConfig?.device_login_enabled === true}
                            deviceLoginVisibleByDefault={
                                accountManagementConfig?.device_login_visible_by_default === true
                            }
                        />}
                        {tab === "register" && <RegisterTab signupAvailable={signupAvailable} integrationPresent={integrationPresent} config={accountManagementConfig} navigateTo={navigateTo} />}
                        {tab === "signup-request-send" && <SignupRequestTab navigateTo={navigateTo} />}
                        {tab === "email-verification" && <EmailVerificationSection navigateTo={navigateTo} />}
                    </div>
                    <DefaultFooter navigateTo={navigateTo} />
                    <IntegrationFrontendAttribution
                        attribution={frontendChrome.attribution}
                        className="absolute bottom-[calc(4.25rem+var(--openchat-safe-bottom,0px))] right-3 z-30 md:bottom-2 md:right-3"
                    />
                </div>
            </div>
        </div>
        <div
            data-testid="landing-action-bar"
            className="pointer-events-none fixed bottom-0 left-0 right-0 z-50 flex items-center justify-between gap-2 px-3 md:right-1/3"
            style={{ paddingBottom: `calc(0.75rem + var(--openchat-safe-bottom, 0px))` }}
        >
            <Button
                variant="ghost"
                size="sm"
                className="pointer-events-auto h-7 select-none gap-1.5 rounded-full border border-border/60 bg-background/70 px-2.5 text-xs font-normal text-muted-foreground shadow-sm backdrop-blur-sm hover:bg-accent hover:text-accent-foreground"
                onClick={() => navigateTo("/docs")}
            >
                <BookOpen className="size-3.5" aria-hidden="true" />
                <span className="hidden sm:inline">Documentation</span>
                <span className="sm:hidden">Docs</span>
            </Button>
            {!homeLinkHidden && (
                <div className="relative isolate">
                    <span aria-hidden="true" className="landing-video-glow hidden sm:block" />
                    <Button
                        variant="ghost"
                        size="sm"
                        className="pointer-events-auto relative h-7 select-none gap-1.5 rounded-full border border-border/60 bg-background/80 px-2.5 text-xs font-normal text-foreground shadow-sm backdrop-blur-sm hover:bg-accent hover:text-accent-foreground"
                        onClick={() => {
                            if (!homeLinkURL) {
                                navigateTo("/overview")
                                return
                            }
                            // A same-origin path keeps client-side navigation; an
                            // absolute URL (e.g. https://home.little-world.com)
                            // leaves the app shell in the same tab.
                            if (homeLinkURL.startsWith("/")) {
                                navigateTo(homeLinkURL)
                                return
                            }
                            window.location.assign(homeLinkURL)
                        }}
                    >
                        <Sparkles className="size-3.5" aria-hidden="true" />
                        {homeLinkLabel ? (
                            <span data-integration-frontend-skip="" className="max-w-[12rem] truncate">{homeLinkLabel}</span>
                        ) : (
                            <>
                                <span className="hidden sm:inline">What can {brandName} do?</span>
                                <span className="sm:hidden">Product</span>
                            </>
                        )}
                    </Button>
                </div>
            )}
        </div>
        <Dialog open={isVideoOpen} onOpenChange={setIsVideoOpen}>
            <DialogContent className="max-w-3xl gap-0 overflow-hidden border-border/60 p-0 sm:max-w-3xl">
                <DialogTitle className="sr-only">Open-Chat demo video</DialogTitle>
                <DialogDescription className="sr-only">
                    Introductory demo video for Open-Chat.
                </DialogDescription>
                <div className="aspect-video w-full bg-black">
                    {isVideoOpen && demoEmbedUrl ? (
                        <iframe
                            src={demoEmbedUrl}
                            title="Open-Chat demo video"
                            className="h-full w-full"
                            allow="autoplay; encrypted-media; picture-in-picture"
                            allowFullScreen
                        />
                    ) : (
                        <div className="flex h-full w-full items-center justify-center text-sm text-muted-foreground">
                            Demo video coming soon
                        </div>
                    )}
                </div>
            </DialogContent>
        </Dialog>
    </>
}

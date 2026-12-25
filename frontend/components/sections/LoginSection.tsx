"use client"

import { Button, Collapsible, CollapsibleContent, CollapsibleTrigger, Text, TextTypes } from "@open-chat-go/ui"
import { ChevronDown, EyeIcon, EyeOff } from 'lucide-react';
import { ReloadIcon } from "@radix-ui/react-icons";
import { zodResolver } from "@hookform/resolvers/zod";
import { Toaster } from "@/components/Toaster"
import { FormProvider, useForm } from "react-hook-form";
import { useState, useEffect, useRef } from "react"
import { mutate } from "swr"
import { Input } from "@/components/Input";
import { z } from "zod";
import {
    FormControl,
    FormField,
    FormItem,
    FormMessage
} from "@/components/Form";
import { MobileServerSelector } from "@/components/mobile/MobileServerSelector";
import { isNativeAppRuntime } from "@open-chat-go/ui";
import { resolveGoogleLoginURI } from "@/lib/googleLoginURI";


const formSchema = z.object({
    email: z.string().min(2, {
        message: "Username must be at least 2 characters.",
    }),
    password: z.string().min(8, {
        message: "Password must be at least 8 characters.",
    }),
    two_factor_code: z.string().optional(),
    recovery_code: z.string().optional(),
})

type ErrorResult = null | { [key: string]: string }
type LoginSuccessResponse = {
    success: boolean
    user?: Record<string, unknown>
}

// Keep the large pill inputs from eating the whole viewport on very short
// screens (native app landscape / near-square devices).
const loginInputClassName =
    "rounded-full py-6 text-lg text-center border-2 [@media(max-height:700px)]:py-4 [@media(max-height:700px)]:text-base [@media(max-height:560px)]:py-3"

// On very short web viewports (small phones / small square screens) the
// reserved-space error slots would push the Login button and the sign-up link
// under the fixed bottom action bar. Hide them there; a validation error still
// renders its FormMessage, so no information is lost.
const loginReservedSlotClassName = "[@media(max-height:560px)]:hidden"

type EmailVerificationStatusResponse = {
    require_email_verification?: boolean
    is_email_verified?: boolean
}

export default function LoginHero({
    navigateTo,
    onSignUpClick,
    signupAvailable = false,
}: {
    navigateTo: (to: string) => void,
    onSignUpClick?: () => void,
    // ci#1150: account creation is contributed by the account_management
    // integration. When that integration is absent (or has sign-up disabled)
    // there is no /sign-up page, so the login form must not advertise one.
    signupAvailable?: boolean,
}) {
    const [showPassword, setShowPassword] = useState(false)
    const togglePasswordVisibility = () => setShowPassword(!showPassword);
    const [error, setError] = useState<ErrorResult>(null)
    const [requiresTwoFactor, setRequiresTwoFactor] = useState(false)
    const autoLoginTriggeredRef = useRef(false)
    const [postLoginRedirect, setPostLoginRedirect] = useState<string>("")
    const [isMobileRuntime, setIsMobileRuntime] = useState(false)
    
    const onSubmit = async () => {
       // Pass only the host (no scheme, no port) so the backend can set the cookie Domain correctly.
       const cookieDomain = typeof window !== "undefined" ? window.location.hostname : "";
       const loginUrl = cookieDomain
          ? `/api/v1/user/login?cookie_domain=${encodeURIComponent(cookieDomain)}`
          : "/api/v1/user/login";
       try {
        const res = await fetch(loginUrl, {
             method: "POST",
             body: JSON.stringify({
                 ...form.getValues()
             })
       })

         if(res.ok){
            const payload = await res.json().catch(() => null) as LoginSuccessResponse | null
            if (payload?.user) {
                mutate('/api/v1/user/self', payload.user, false)
            }

            for (let i = 0; i < 5; i++) {
                try {
                    const selfUser = await mutate('/api/v1/user/self')
                    if (selfUser) break
                } catch {
                    // Session cookie might still be settling on first login response.
                }
                await new Promise((resolve) => setTimeout(resolve, 150))
            }
            const verifyResponse = await fetch("/api/v1/integrations/account_management/email-verification/status")
            if (verifyResponse.ok) {
                const verifyPayload = await verifyResponse.json().catch(() => ({})) as EmailVerificationStatusResponse
                if (verifyPayload.require_email_verification && !verifyPayload.is_email_verified) {
                    const loginEmail = String(form.getValues("email") || "").trim()
                    navigateTo(loginEmail ? `/email-verification?email=${encodeURIComponent(loginEmail)}` : "/email-verification")
                    return
                }
            }
            navigateTo(postLoginRedirect || "/chat")
         }else{
            const json = await res.json().catch(() => null)
                if (json?.requires_two_factor) {
                    setRequiresTwoFactor(true)
                    setError({ non_field_errors: json?.error || "Two-factor code required" })
                } else {
                    setError({ non_field_errors: json?.error || "Error occurred while logging in." })
                }
                if (!json) {
                    const text = await res.text().catch(() => "Error occurred while logging in.")
                    setError({ non_field_errors: text || "Error occurred while logging in." })
                }
         }
       } catch (e: any) {
        setError({ non_field_errors: e?.message || "Error occurred while logging in." })
       }
    }

    const form = useForm<z.infer<typeof formSchema>>({
        resolver: zodResolver(formSchema),
        defaultValues: {
            email: "",
            password: "",
            two_factor_code: "",
            recovery_code: ""
        },
    })

    useEffect(() => {
        setIsMobileRuntime(isNativeAppRuntime())
    }, [])

    useEffect(() => {
        if (typeof window === "undefined") return

        const unquote = (value: string) => {
            const trimmed = value.trim()
            if (trimmed.length >= 2 && ((trimmed.startsWith('"') && trimmed.endsWith('"')) || (trimmed.startsWith("'") && trimmed.endsWith("'")))) {
                return trimmed.slice(1, -1)
            }
            return trimmed
        }

        const params = new URLSearchParams(window.location.search)
        const usernameRaw = params.get("username") ?? params.get("email")
        const passwordRaw = params.get("password")
        const redirectRaw = params.get("redirect") ?? params.get("next")
        const autoLogin = (params.get("auto_login") ?? "").toLowerCase() === "true"

        if (redirectRaw) {
            const trimmedRedirect = redirectRaw.trim()
            if (trimmedRedirect.startsWith("/")) {
                setPostLoginRedirect(trimmedRedirect)
            } else {
                try {
                    const parsed = new URL(trimmedRedirect, window.location.origin)
                    if (parsed.origin === window.location.origin) {
                        setPostLoginRedirect(`${parsed.pathname}${parsed.search}${parsed.hash}`)
                    }
                } catch {
                }
            }
        }

        const username = usernameRaw ? unquote(usernameRaw) : ""
        const password = passwordRaw ? unquote(passwordRaw) : ""

        if (username) {
            form.setValue("email", username, { shouldDirty: true })
        }
        if (password) {
            form.setValue("password", password, { shouldDirty: true })
        }

        if (params.size > 0) {
            window.history.replaceState(null, "", `${window.location.pathname}${window.location.hash}`)
        }

        if (autoLogin && username && password && !autoLoginTriggeredRef.current) {
            autoLoginTriggeredRef.current = true
            window.setTimeout(() => {
                form.handleSubmit(onSubmit)()
            }, 0)
        }
    }, [form]);


    useEffect(() => {
        if (error) {
            Object.keys(error).forEach((key) => {
                form.setError(key, {
                    type: "server",
                    message: error[key],
                })
            });
        }
    }, [error])

    const {
        formState: { errors }
    } = form;
    console.log(error, errors)

    return (
        <div className="flex flex-col relative w-full gap-0">
            {isMobileRuntime && (
                <div className="pb-3">
                    <MobileServerSelector
                        onStatus={(message) => setError({ non_field_errors: message })}
                    />
                </div>
            )}
            <FormProvider {...form}>
                <form id="login-form" className="flex flex-col gap-0" onSubmit={form.handleSubmit(onSubmit)}>
                <FormField
                    control={form.control}
                    name="email"
                    render={({ field }) => (
                        <FormItem
                            className="w-full space-y-0"
                        >
                            <FormControl className="">
                                <Input
                                    type="text"
                                    inputMode="email"
                                    autoCapitalize="none"
                                    autoCorrect="off"
                                    autoComplete="username"
                                    placeholder="Username or Email"
                                    {...field}
                                     className={loginInputClassName}
                                />
                            </FormControl>
                            <FormMessage className="text-center" />
                            {!errors?.email && <Text type={TextTypes.Body6} color="destructive" center tag="div" className={loginReservedSlotClassName}>&#8203;</Text>}
                        </FormItem>
                    )} />
                <FormField
                    control={form.control}
                    name="password"
                    render={({ field }) => (
                        <FormItem
                            className="w-full space-y-0"
                        >
                            <FormControl>
                                <div className="relative">
                                    <Input type={showPassword ? 'text' : 'password'} placeholder="Password" {...field} className={loginInputClassName} />
                                    <div className="absolute inset-y-0 right-0 pr-3 flex items-center text-muted-foreground cursor-pointer">
                                        {showPassword ? (
                                            <EyeOff className="h-6 w-6" onClick={togglePasswordVisibility} />
                                        ) : (
                                            <EyeIcon className="h-6 w-6" onClick={togglePasswordVisibility} />
                                        )}
                                    </div>
                                </div>
                            </FormControl>
                            <FormMessage className="text-center" />
                            {!errors?.password && <Text type={TextTypes.Body6} color="destructive" center tag="div" className={loginReservedSlotClassName}>&#8203;</Text>}
                        </FormItem>
                    )}
                />
                {requiresTwoFactor && (
                    <>
                        <FormField
                            control={form.control}
                            name="two_factor_code"
                            render={({ field }) => (
                                <FormItem
                                    className="w-full space-y-0"
                                >
                                    <FormControl>
                                        <Input type="text" placeholder="2FA Code" {...field} className={loginInputClassName} />
                                    </FormControl>
                                    <FormMessage className="text-center" />
                                    {!errors?.two_factor_code && <Text type={TextTypes.Body6} color="destructive" center tag="div" className={loginReservedSlotClassName}>&#8203;</Text>}
                                </FormItem>
                            )}
                        />
                        <Text type={TextTypes.Body6} color="muted" center className="-mt-4 mb-2">
                            or use a recovery code
                        </Text>
                        <FormField
                            control={form.control}
                            name="recovery_code"
                            render={({ field }) => (
                                <FormItem
                                    className="w-full space-y-0"
                                >
                                    <FormControl>
                                        <Input type="text" placeholder="Recovery Code" {...field} className={loginInputClassName} />
                                    </FormControl>
                                    <FormMessage className="text-center" />
                                    {!errors?.recovery_code && <Text type={TextTypes.Body6} color="destructive" center tag="div" className={loginReservedSlotClassName}>&#8203;</Text>}
                                </FormItem>
                            )}
                        />
                    </>
                )}
                <Button variant="outline" type="submit" className="rounded-full border-2" disabled={form.formState.isSubmitting}>
                    {form.formState.isSubmitting && <ReloadIcon className="mr-2 h-4 w-4 animate-spin" />}
                    Login
                </Button>
                {errors?.non_field_errors && (
                    <Text type={TextTypes.Body6} color="destructive" center tag="span">
                        {error?.non_field_errors}
                    </Text>
                )}
                {!errors?.non_field_errors && <Text type={TextTypes.Body6} color="destructive" center tag="div" className={loginReservedSlotClassName}>&#8203;</Text>}
                {signupAvailable && (
                <Button
                    variant="ghost"
                    type="button"
                    className="rounded-full"
                    data-testid="login-signup-button"
                    onClick={() => {
                        if (onSignUpClick) {
                            onSignUpClick()
                            return
                        }
                        navigateTo("/")
                    }}
                >
                    No account yet? Sign up
                </Button>
                )}
                </form>
            </FormProvider>
        </div>
    );
}


// The identity provider integration reports the configured preset (keycloak,
// authentik, generic) and never the raw issuer branding, so the label is
// derived from the preset with SSO as the neutral fallback.
const identityProviderLabels: Record<string, string> = {
    keycloak: "Keycloak",
    authentik: "Authentik",
    generic: "SSO",
}

function identityProviderLabel(config: { provider?: string; preset?: string; name?: string } | null): string {
    const key = (config?.preset || config?.provider || "").toLowerCase()
    if (key && identityProviderLabels[key]) {
        return identityProviderLabels[key]
    }
    if (key) {
        return key.replace(/^./, (c) => c.toUpperCase())
    }
    return "SSO"
}

export function LoginSection({
    sectionId = "login",
    navigateTo,
    onSignUpClick,
    signupAvailable = false,
    googleLoginEnabled = false,
    googleLoginVisibleByDefault = false,
    deviceLoginEnabled = false,
    deviceLoginVisibleByDefault = false,
    googleClientID,
    googleLoginRedirectURL,
}: {
    sectionId?: string,
    navigateTo: (to: string) => void,
    onSignUpClick?: () => void,
    signupAvailable?: boolean,
    googleLoginEnabled?: boolean,
    googleLoginVisibleByDefault?: boolean,
    deviceLoginEnabled?: boolean,
    deviceLoginVisibleByDefault?: boolean,
    googleClientID?: string,
    googleLoginRedirectURL?: string,
}) {
    const googleButtonRef = useRef<HTMLDivElement | null>(null)
    const [googleOpen, setGoogleOpen] = useState(
        googleLoginVisibleByDefault === true,
    )
    const [deviceOpen, setDeviceOpen] = useState(
        deviceLoginVisibleByDefault === true,
    )
    const [ssoOpen, setSsoOpen] = useState(false)
    const [ssoConfig, setSsoConfig] = useState<{ enabled?: boolean; login_start_url?: string; provider?: string; preset?: string; name?: string } | null>(null)

    // The account management config is fetched asynchronously, so open the
    // Google control once the flag arrives (ci#1594). Applied only once, so a
    // user who collapses it again is not overridden by a re-render.
    const googleAutoOpenedRef = useRef(false)
    useEffect(() => {
        if (googleLoginVisibleByDefault && !googleAutoOpenedRef.current) {
            googleAutoOpenedRef.current = true
            setGoogleOpen(true)
        }
    }, [googleLoginVisibleByDefault])

    // Device-code login uses the same async config hand-off: it is expanded by
    // default once the config reports the (default-on) visible flag, and a
    // deployment can opt into collapsed mode or disable it entirely.
    const deviceAutoOpenedRef = useRef(false)
    useEffect(() => {
        if (deviceLoginEnabled && deviceLoginVisibleByDefault && !deviceAutoOpenedRef.current) {
            deviceAutoOpenedRef.current = true
            setDeviceOpen(true)
        }
    }, [deviceLoginEnabled, deviceLoginVisibleByDefault])

    useEffect(() => {
        let cancelled = false
        fetch("/api/v1/integrations/identity_provider/config", { headers: { Accept: "application/json" } })
            .then((res) => (res.ok ? res.json() : null))
            .then((cfg) => {
                if (!cancelled && cfg?.enabled && cfg?.login_start_url) {
                    setSsoConfig(cfg)
                }
            })
            .catch(() => undefined)
        return () => {
            cancelled = true
        }
    }, [])

    useEffect(() => {
        if (!googleLoginEnabled || !googleClientID || !googleLoginRedirectURL || !googleOpen) {
            return
        }

        const renderGoogleButton = () => {
            const google = (window as any).google
            if (!google?.accounts?.id || !googleButtonRef.current) {
                return
            }
            google.accounts.id.initialize({
                client_id: googleClientID,
                context: "signin",
                ux_mode: "redirect",
                login_uri: resolveGoogleLoginURI(googleLoginRedirectURL, window.location.origin),
            })
            googleButtonRef.current.innerHTML = ""
            google.accounts.id.renderButton(googleButtonRef.current, {
                type: "standard",
                shape: "pill",
                theme: "outline",
                text: "signin_with",
                size: "large",
            })
        }

        if ((window as any).google?.accounts?.id) {
            renderGoogleButton()
            return
        }

        const existingScript = document.querySelector('script[src="https://accounts.google.com/gsi/client"]') as HTMLScriptElement | null
        if (existingScript) {
            existingScript.addEventListener("load", renderGoogleButton, { once: true })
            return () => existingScript.removeEventListener("load", renderGoogleButton)
        }

        const script = document.createElement("script")
        script.src = "https://accounts.google.com/gsi/client"
        script.async = true
        script.defer = true
        script.onload = renderGoogleButton
        document.body.appendChild(script)

        return () => {
            script.onload = null
        }
    }, [googleLoginEnabled, googleClientID, googleLoginRedirectURL, googleOpen])

    return <div className="container w-full max-w-xl py-2 sm:py-10 [@media(max-height:700px)]:py-0 [@media(max-height:560px)]:py-0 flex flex-col items-center content-center text-foreground" id={sectionId}>
        <div className="flex flex-col items-center content-center justify-center pb-2 [@media(max-height:560px)]:pb-0">
            <Text type={TextTypes.Heading5} tag="h1" bold center>
                Welcome back!
            </Text>
            <Text type={TextTypes.Body4} center>
                To Open-Chat! Login:
            </Text>
        </div>
        {ssoConfig?.enabled && ssoConfig.login_start_url && (
            <Collapsible open={ssoOpen} onOpenChange={setSsoOpen} className="mb-2 [@media(max-height:560px)]:mb-0 flex flex-col items-center">
                <CollapsibleTrigger asChild>
                    <Button type="button" variant="ghost" className="h-auto px-2 py-1 text-xs text-muted-foreground hover:text-foreground">
                        or login with {identityProviderLabel(ssoConfig)}
                        <ChevronDown className={`ml-1 h-3 w-3 transition-transform ${ssoOpen ? "rotate-180" : ""}`} />
                    </Button>
                </CollapsibleTrigger>
                <CollapsibleContent className="CollapsibleContent">
                    <Button
                        type="button"
                        variant="outline"
                        className="rounded-full"
                        onClick={() => {
                            window.location.href = ssoConfig.login_start_url as string
                        }}
                    >
                        Continue with {identityProviderLabel(ssoConfig)}
                    </Button>
                </CollapsibleContent>
            </Collapsible>
        )}
        {googleLoginEnabled && googleClientID && googleLoginRedirectURL && (
            <Collapsible open={googleOpen} onOpenChange={setGoogleOpen} className="mb-2 [@media(max-height:560px)]:mb-0 flex flex-col items-center">
                <CollapsibleTrigger asChild>
                    <Button type="button" variant="ghost" className="h-auto px-2 py-1 text-xs text-muted-foreground hover:text-foreground">
                        or login w Google
                        <ChevronDown className={`ml-1 h-3 w-3 transition-transform ${googleOpen ? "rotate-180" : ""}`} />
                    </Button>
                </CollapsibleTrigger>
                <CollapsibleContent className="CollapsibleContent">
                    <div ref={googleButtonRef} />
                </CollapsibleContent>
            </Collapsible>
        )}
        {deviceLoginEnabled && (
            <Collapsible open={deviceOpen} onOpenChange={setDeviceOpen} className="mb-2 [@media(max-height:560px)]:mb-0 flex flex-col items-center">
                <CollapsibleTrigger asChild>
                    <Button
                        type="button"
                        variant="ghost"
                        className="h-auto px-2 py-1 text-xs text-muted-foreground hover:text-foreground"
                        data-testid="device-login-toggle"
                    >
                        or login with device code
                        <ChevronDown className={`ml-1 h-3 w-3 transition-transform ${deviceOpen ? "rotate-180" : ""}`} />
                    </Button>
                </CollapsibleTrigger>
                <CollapsibleContent className="CollapsibleContent">
                    <Button
                        type="button"
                        variant="outline"
                        className="rounded-full"
                        data-testid="device-login-button"
                        onClick={() => navigateTo("/device_login")}
                    >
                        Login with device code
                    </Button>
                </CollapsibleContent>
            </Collapsible>
        )}
        <LoginHero navigateTo={navigateTo} onSignUpClick={onSignUpClick} signupAvailable={signupAvailable} />
        <Toaster />
    </div>
}

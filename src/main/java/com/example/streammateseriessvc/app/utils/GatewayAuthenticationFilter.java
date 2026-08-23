package com.example.streammateseriessvc.app.utils;

import jakarta.servlet.FilterChain;
import jakarta.servlet.ServletException;
import jakarta.servlet.http.HttpServletRequest;
import jakarta.servlet.http.HttpServletResponse;
import org.springframework.security.authentication.UsernamePasswordAuthenticationToken;
import org.springframework.security.core.context.SecurityContextHolder;
import org.springframework.web.filter.OncePerRequestFilter;

import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.util.List;

/**
 * Trusts headers set by lumo-api-gateway instead of verifying a Clerk session
 * JWT itself — the gateway is the only place that talks to Clerk's JWKS (see
 * its own ClerkAuthenticationFilter). Same dual-list pattern already used by
 * lumo-user-svc / lumo-payments-svc / lumo-movies-svc:
 *
 *  - protectedPathPrefixes (comment-mutating endpoints only — posting,
 *    updating, deleting a comment): requires X-Internal-Api-Key (proves the
 *    caller is the gateway) AND X-Clerk-User-Id (the Clerk id the gateway
 *    already verified) — the latter becomes the Authentication principal so
 *    controllers can read it via SecurityContextHolder.
 *
 * Everything else (browsing series, reading comments) stays public, same as
 * before this filter existed — this service had no auth at all previously,
 * which is exactly why anyone could post/delete comments as anyone else.
 */
public class GatewayAuthenticationFilter extends OncePerRequestFilter {

    public static final String CLERK_USER_ID_HEADER = "X-Clerk-User-Id";
    public static final String INTERNAL_API_KEY_HEADER = "X-Internal-Api-Key";

    private final byte[] internalApiKey;
    private final List<String> protectedPathPrefixes;

    public GatewayAuthenticationFilter(String internalApiKey, List<String> protectedPathPrefixes) {
        this.internalApiKey = internalApiKey.getBytes(StandardCharsets.UTF_8);
        this.protectedPathPrefixes = protectedPathPrefixes;
    }

    @Override
    protected void doFilterInternal(HttpServletRequest request, HttpServletResponse response, FilterChain filterChain)
            throws ServletException, IOException {

        String uri = request.getRequestURI();
        boolean isProtected = protectedPathPrefixes.stream()
                .anyMatch(prefix -> uri.equals(prefix) || uri.startsWith(prefix + "/"));

        if (!isProtected) {
            filterChain.doFilter(request, response);
            return;
        }

        if (!isFromGateway(request)) {
            response.setStatus(HttpServletResponse.SC_UNAUTHORIZED);
            return;
        }

        String clerkUserId = request.getHeader(CLERK_USER_ID_HEADER);
        if (clerkUserId == null || clerkUserId.isBlank()) {
            response.setStatus(HttpServletResponse.SC_UNAUTHORIZED);
            return;
        }

        SecurityContextHolder.getContext().setAuthentication(
                new UsernamePasswordAuthenticationToken(clerkUserId, null, List.of())
        );

        filterChain.doFilter(request, response);
    }

    // Constant-time comparison so a mistyped/guessed key can't be brute-forced
    // faster by timing how quickly String.equals() bails out on the first
    // mismatched byte.
    private boolean isFromGateway(HttpServletRequest request) {
        String provided = request.getHeader(INTERNAL_API_KEY_HEADER);
        if (provided == null) return false;

        return MessageDigest.isEqual(provided.getBytes(StandardCharsets.UTF_8), internalApiKey);
    }
}

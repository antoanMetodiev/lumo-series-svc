package com.example.streammateseriessvc.app.configs;

import com.example.streammateseriessvc.app.utils.GatewayAuthenticationFilter;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.context.annotation.Bean;
import org.springframework.context.annotation.Configuration;
import org.springframework.security.config.annotation.web.builders.HttpSecurity;
import org.springframework.security.config.annotation.web.configurers.AbstractHttpConfigurer;
import org.springframework.security.config.http.SessionCreationPolicy;
import org.springframework.security.web.SecurityFilterChain;
import org.springframework.security.web.authentication.www.BasicAuthenticationFilter;

import java.util.List;

/**
 * This service only ever gets called by lumo-api-gateway (Feign, no browser
 * traffic), so there's no CORS config to speak of — just the internal trust
 * filter. Only comment-mutating endpoints require a verified Clerk session
 * (via the gateway); browsing series and reading comments stays fully public,
 * same as before this filter existed.
 */
@Configuration
public class SecurityConfig {

    private static final List<String> PROTECTED_PATHS = List.of(
            "/post-series-comment", "/update-series-comment", "/delete-series-comment", "/react-series-comment"
    );

    @Bean
    public GatewayAuthenticationFilter gatewayAuthenticationFilter(@Value("${internal.service-secret}") String internalServiceSecret) {
        return new GatewayAuthenticationFilter(internalServiceSecret, PROTECTED_PATHS);
    }

    @Bean
    public SecurityFilterChain securityFilterChain(HttpSecurity http, GatewayAuthenticationFilter gatewayAuthenticationFilter) throws Exception {
        http
                .csrf(AbstractHttpConfigurer::disable)
                .sessionManagement(session -> session.sessionCreationPolicy(SessionCreationPolicy.STATELESS))
                .authorizeHttpRequests(auth -> auth.anyRequest().permitAll())
                .addFilterBefore(gatewayAuthenticationFilter, BasicAuthenticationFilter.class);

        return http.build();
    }
}

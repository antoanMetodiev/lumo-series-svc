package com.example.streammateseriessvc;

import org.springframework.boot.SpringApplication;
import org.springframework.boot.autoconfigure.SpringBootApplication;
import org.springframework.retry.annotation.EnableRetry;
import org.springframework.scheduling.annotation.EnableScheduling;

@EnableScheduling
@SpringBootApplication
@EnableRetry
public class StreamMateSeriesSvcApplication {

    public static void main(String[] args) {
        SpringApplication.run(StreamMateSeriesSvcApplication.class, args);
    }
}

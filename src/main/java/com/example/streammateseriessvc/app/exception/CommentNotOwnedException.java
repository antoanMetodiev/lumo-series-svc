package com.example.streammateseriessvc.app.exception;

import org.springframework.http.HttpStatus;
import org.springframework.web.bind.annotation.ResponseStatus;

// The caller is a real, Clerk-verified user (the gateway wouldn't have let
// the request through otherwise) — just not the author of this particular
// comment. See SeriesService.updateSeriesComment / deleteSeriesComment.
@ResponseStatus(HttpStatus.FORBIDDEN)
public class CommentNotOwnedException extends RuntimeException {

    public CommentNotOwnedException(String message) {
        super(message);
    }
}

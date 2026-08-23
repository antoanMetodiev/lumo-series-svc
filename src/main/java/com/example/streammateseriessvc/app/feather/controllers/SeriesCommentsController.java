package com.example.streammateseriessvc.app.feather.controllers;

import com.example.streammateseriessvc.app.feather.dtos.CommentReactionsResponse;
import com.example.streammateseriessvc.app.feather.models.SeriesComment;
import com.example.streammateseriessvc.app.feather.services.SeriesService;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.web.bind.annotation.*;

import java.util.Arrays;
import java.util.List;
import java.util.Map;
import java.util.UUID;

/**
 * Reading comments is public; posting/updating/deleting requires a verified
 * Clerk session — see SecurityConfig.PROTECTED_PATHS and
 * GatewayAuthenticationFilter. X-Clerk-User-Id is the gateway's already-verified
 * caller identity, never anything the client body could spoof.
 */
@RestController
public class SeriesCommentsController {

    private final SeriesService seriesService;

    @Autowired
    public SeriesCommentsController(SeriesService seriesService) {
        this.seriesService = seriesService;
    }

    @PostMapping("/post-series-comment")
    public void postComment(@RequestParam String authorUsername,
                            @RequestParam String authorFullName,
                            @RequestParam String authorImgURL,
                            @RequestParam String commentText,
                            @RequestParam String createdAt,
                            @RequestParam String movieId,
                            @RequestHeader("X-Clerk-User-Id") String authorId) {

        this.seriesService.postComment(authorUsername, authorFullName, authorImgURL,
                commentText, createdAt, authorId, movieId);
    }

    @PutMapping("/update-series-comment")
    public void updateSeriesComment(@RequestParam String commentId,
                                    @RequestParam String movieId,
                                    @RequestParam String commentText,
                                    @RequestHeader("X-Clerk-User-Id") String requesterId) {

        this.seriesService.updateSeriesComment(commentId, movieId, commentText, requesterId);
    }

    @DeleteMapping("/delete-series-comment")
    public void deleteSeriesComment(@RequestParam String commentId,
                                    @RequestParam String movieId,
                                    @RequestHeader("X-Clerk-User-Id") String requesterId) {

        this.seriesService.deleteSeriesComment(commentId, movieId, requesterId);
    }

    @GetMapping("/get-next-10-series-comments")
    public List<SeriesComment> getNext10SeriesComments(@RequestParam int order,
                                                       @RequestParam String currentCinemaRecordId) {

        return this.seriesService.getNext10Comments(order, UUID.fromString(currentCinemaRecordId));
    }

    @PutMapping("/react-series-comment")
    public void reactToSeriesComment(@RequestParam String commentId,
                                     @RequestParam String reactionType,
                                     @RequestParam String authorUsername,
                                     @RequestParam String authorFullName,
                                     @RequestParam String authorImgURL,
                                     @RequestHeader("X-Clerk-User-Id") String requesterId) {

        this.seriesService.reactToComment(commentId, reactionType, requesterId, authorUsername, authorFullName, authorImgURL);
    }

    @GetMapping("/get-series-comments-reactions")
    public Map<String, CommentReactionsResponse> getSeriesCommentsReactions(@RequestParam String commentIds) {
        List<UUID> ids = Arrays.stream(commentIds.split(","))
                .map(String::trim)
                .filter(id -> !id.isEmpty())
                .map(UUID::fromString)
                .toList();

        return this.seriesService.getReactionsForComments(ids);
    }
}

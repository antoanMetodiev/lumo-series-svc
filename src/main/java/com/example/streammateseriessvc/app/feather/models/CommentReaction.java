package com.example.streammateseriessvc.app.feather.models;

import jakarta.persistence.*;
import lombok.AllArgsConstructor;
import lombok.Data;
import lombok.NoArgsConstructor;
import lombok.experimental.Accessors;

import java.util.UUID;

@Entity
@Table(name = "series_comment_reactions", uniqueConstraints = @UniqueConstraint(columnNames = {"comment_id", "user_id"}))
@Data
@AllArgsConstructor
@NoArgsConstructor
@Accessors(chain = true)
public class CommentReaction {

    @Id
    @GeneratedValue(strategy = GenerationType.UUID)
    private UUID id;

    @ManyToOne
    @JoinColumn(name = "comment_id", nullable = false)
    private SeriesComment comment;

    // Clerk user id of whoever reacted — same reasoning as SeriesComment.authorId.
    @Column(name = "user_id", nullable = false)
    private String userId;

    @Column(nullable = false, name = "username")
    private String username;

    @Column(nullable = false, name = "full_name")
    private String fullName;

    @Column(name = "img_url")
    private String imgURL;

    @Enumerated(EnumType.STRING)
    @Column(nullable = false, name = "reaction_type")
    private ReactionType reactionType;

    @Column(nullable = false, name = "created_at")
    private String createdAt;
}

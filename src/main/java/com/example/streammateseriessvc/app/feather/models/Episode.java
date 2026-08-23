package com.example.streammateseriessvc.app.feather.models;

import com.example.streammateseriessvc.app.utils.StringListConverter;
import com.fasterxml.jackson.annotation.JsonBackReference;
import jakarta.persistence.*;
import lombok.Getter;
import lombok.Setter;
import lombok.experimental.Accessors;

import java.util.ArrayList;
import java.util.List;
import java.util.UUID;

@Table(name = "episodes")
@Entity
@Getter
@Setter
@Accessors(chain = true)
public class Episode {

    @Id
    @GeneratedValue
    private UUID id;

    @Column(name = "video_url", unique = true, nullable = false)
    private String videoURL;

    @Column(name = "poster_img_url")
    private String posterImgURL;

    @Column(name = "episode_title")
    private String episodeTitle;

    @Column(name = "air_date")
    private String airDate;

    @Column(columnDefinition = "TEXT")
    private String description;

    @Column
    private String runtime;

    @Column(name = "tmdb_rating")
    private String tmdbRating;

    @Column
    private String season;

    @Column(name = "episode_number")
    private String episodeNumber;

    @Column(name = "video_urls", columnDefinition = "TEXT")
    @Convert(converter = StringListConverter.class)
    private List<String> videoURLs = new ArrayList<>();

    @ManyToOne
    @JoinColumn(name = "series_id", nullable = false)
    @JsonBackReference
    private Series series;
}

package com.example.streammateseriessvc.app.feather.dtos;

import lombok.AllArgsConstructor;
import lombok.Data;
import lombok.NoArgsConstructor;

import java.util.ArrayList;
import java.util.List;

@Data
@AllArgsConstructor
@NoArgsConstructor
public class CommentReactionsResponse {

    private List<ReactorDto> likes = new ArrayList<>();
    private List<ReactorDto> dislikes = new ArrayList<>();
}
